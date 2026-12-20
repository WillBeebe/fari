package interp

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (rt *Runtime) holdTemp(v Value) {
	rt.adjustTemp(v, 1)
}

func (rt *Runtime) releaseTemp(v Value) {
	rt.adjustTemp(v, -1)
}

func (rt *Runtime) adjustTemp(v Value, delta int) {
	walkValue(v, func(cur Value) {
		if cur.Origin != "" && cur.Discipline != spec.UseReusable {
			next := rt.tempOrigins[cur.Origin] + delta
			if next <= 0 {
				delete(rt.tempOrigins, cur.Origin)
			} else {
				rt.tempOrigins[cur.Origin] = next
			}
		}
	})
}

func (rt *Runtime) evalRefrainBody(ref *spec.RefrainIR) (stepOutcome, error) {
	if ref.Body == nil {
		return normalOutcome(UnitVal()), nil
	}
	out, err := rt.eval(ref.Body)
	if err != nil {
		return stepOutcome{}, err
	}
	if out.exit.Tag == spec.ExitReturn {
		out.exit = spec.NormalExit()
	}
	return out, nil
}

func (rt *Runtime) eval(expr spec.ExprIR) (stepOutcome, error) {
	if expr == nil {
		return normalOutcome(UnitVal()), nil
	}
	if err := rt.step(expr.IRSpan()); err != nil {
		return stepOutcome{}, err
	}

	switch e := expr.(type) {
	case *spec.IRConst:
		return rt.evalConst(e), nil

	case *spec.IRVar:
		return rt.evalVar(e)

	case *spec.IRMove:
		return rt.evalMove(e)

	case *spec.IRCopy:
		return rt.evalCopy(e)

	case *spec.IRDrop:
		return rt.evalDrop(e)

	case *spec.IRLet:
		return rt.evalLet(e)

	case *spec.IRSeq:
		return rt.evalSeq(e)

	case *spec.IRTuple:
		return rt.evalTuple(e)

	case *spec.IRList:
		return rt.evalList(e)

	case *spec.IRRecord:
		return rt.evalRecord(e)

	case *spec.IRCtor:
		return rt.evalCtor(e)

	case *spec.IRField:
		return rt.evalField(e)

	case *spec.IRCase:
		return rt.evalCase(e)

	case *spec.IRIf:
		return rt.evalIf(e)

	case *spec.IRApply:
		return rt.evalApply(e)

	case *spec.IRPrim:
		return rt.evalPrim(e)

	case *spec.IRClosure:
		return rt.evalClosure(e)

	case *spec.IRPack:
		return rt.evalPack(e)

	case *spec.IROpen:
		return rt.evalOpen(e)

	case *spec.IRHandle:
		return rt.evalHandle(e)

	case *spec.IREncore:
		return rt.evalEncore(e)

	case *spec.IRRepeat:
		return rt.evalRepeat(e)

	case *spec.IRBreak:
		return stepOutcome{val: UnitVal(), exit: spec.BreakExit(e.Label)}, nil

	case *spec.IRUsing:
		return rt.evalUsing(e)

	case *spec.IRScope:
		return rt.evalScope(e)

	case *spec.IRReturn:
		out, err := rt.eval(e.Value)
		if err != nil || out.exit.Tag != spec.ExitNormal {
			return out, err
		}
		out.exit = spec.ReturnExit()
		return out, nil

	case *spec.IRFail:
		return rt.evalFail(e)

	case *spec.IRAbort:
		return stepOutcome{
			val:         UnitVal(),
			exit:        spec.AbortExit(),
			abortReason: e.Reason,
		}, nil

	case *spec.IRCoerce:
		return rt.eval(e.Value)

	case *spec.IRFrameSend:
		return rt.evalFrameSend(e)

	case *spec.IRServe:
		return rt.evalServe(e)

	default:
		return stepOutcome{}, spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "unsupported ExprIR node %T", expr)
	}
}

func (rt *Runtime) evalConst(e *spec.IRConst) stepOutcome {
	switch e.Kind {
	case spec.ConstUnit:
		return normalOutcome(UnitVal())
	case spec.ConstBool:
		return normalOutcome(BoolVal(e.Bool))
	case spec.ConstInt:
		dim := e.Dim
		if dim.Var == "" && len(dim.Entries) == 0 {
			dim = spec.DimOne()
		}
		return normalOutcome(QuantityVal(e.Uint, dim))
	case spec.ConstString:
		return normalOutcome(StringVal(e.Str))
	case spec.ConstBytes:
		rt.cost.AllocBytes += uint64(len(e.Bytes))
		return normalOutcome(BytesVal(e.Bytes))
	case spec.ConstGlyphWord:
		rt.cost.AllocBytes += uint64(len(e.Glyphs) * 2)
		return normalOutcome(GlyphWordVal(e.Glyphs))
	default:
		return normalOutcome(UnitVal())
	}
}

func (rt *Runtime) evalVar(e *spec.IRVar) (stepOutcome, error) {
	ent, ok := rt.env.lookup(e.Name)
	if !ok {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unbound variable %q", e.Name)
	}
	if ent.moved {
		orig, _, _ := firstNonReusableOrigin(ent.val)
		if orig == "" {
			orig = e.Origin
		}
		return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "use of moved variable %q", e.Name).WithOrigin(string(orig))
	}
	v := ent.val
	if hasNonReusableOrigin(v) {
		// Reading a variable containing any linear/affine origin moves it.
		ent.moved = true
		rt.holdTemp(v)
	}
	return normalOutcome(v), nil
}

func (rt *Runtime) evalMove(e *spec.IRMove) (stepOutcome, error) {
	ent, ok := rt.env.lookup(e.Name)
	if !ok {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unbound variable %q in move", e.Name)
	}
	if ent.moved {
		orig := e.Origin
		if orig == "" {
			orig, _, _ = firstNonReusableOrigin(ent.val)
		}
		return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "duplicate move of %q", e.Name).WithOrigin(string(orig))
	}
	ent.moved = true
	v := ent.val
	rt.holdTemp(v)
	return normalOutcome(v), nil
}

func (rt *Runtime) evalCopy(e *spec.IRCopy) (stepOutcome, error) {
	ent, ok := rt.env.lookup(e.Name)
	if !ok {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unbound variable %q in copy", e.Name)
	}
	if ent.moved {
		orig, _, _ := firstNonReusableOrigin(ent.val)
		return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "cannot copy moved variable %q", e.Name).WithOrigin(string(orig))
	}
	if orig, disc, ok := firstNonReusableOrigin(ent.val); ok {
		return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "cannot copy non-reusable %s variable %q", disc, e.Name).WithOrigin(string(orig))
	}
	return normalOutcome(ent.val), nil
}

func (rt *Runtime) evalDrop(e *spec.IRDrop) (stepOutcome, error) {
	ent, ok := rt.env.lookup(e.Name)
	if !ok {
		if e.Origin != "" {
			if err := rt.dropOrigin(e.Origin, e.Span); err != nil {
				return stepOutcome{}, err
			}
		}
		return normalOutcome(UnitVal()), nil
	}
	if ent.moved {
		orig, _, _ := firstNonReusableOrigin(ent.val)
		if orig == "" {
			orig = e.Origin
		}
		return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "cannot drop already moved variable %q", e.Name).WithOrigin(string(orig))
	}
	if hasNonReusableOrigin(ent.val) {
		if err := rt.dropValueOrigins(ent.val, e.Span); err != nil {
			return stepOutcome{}, err
		}
	} else if e.Origin != "" {
		if err := rt.dropOrigin(e.Origin, e.Span); err != nil {
			return stepOutcome{}, err
		}
	}
	ent.moved = true
	return normalOutcome(UnitVal()), nil
}

func (rt *Runtime) evalLet(e *spec.IRLet) (stepOutcome, error) {
	valOut, err := rt.eval(e.Value)
	if err != nil || valOut.exit.Tag != spec.ExitNormal {
		return valOut, err
	}
	v := valOut.val
	if e.Origin != "" && v.Origin == "" && !hasNonReusableOrigin(v) {
		disc := spec.UseReusable
		if e.BindTy != nil {
			disc = e.BindTy.Discipline()
		}
		if disc != spec.UseReusable {
			v.Origin = e.Origin
			v.Discipline = disc
			if err := rt.registerValueOrigins(v, e.Name, true, e.Span); err != nil {
				return stepOutcome{}, err
			}
			rt.holdTemp(v)
		}
	} else {
		if err := rt.registerValueOrigins(v, e.Name, true, e.Span); err != nil {
			return stepOutcome{}, err
		}
	}

	if e.Name == "" || e.Name == "_" {
		if derr := rt.discardTempValue(v, e.Span); derr != nil {
			return stepOutcome{}, derr
		}
		return rt.eval(e.Body)
	}

	childEnv := newEnvFrame(rt.env)
	childEnv.bind(e.Name, v)
	rt.releaseTemp(v)

	prevEnv := rt.env
	rt.env = childEnv
	bodyOut, err := rt.eval(e.Body)
	rt.env = prevEnv
	if err != nil {
		return stepOutcome{}, err
	}
	if ferr := rt.checkFrameExit(childEnv, e.Span); ferr != nil {
		return stepOutcome{}, ferr
	}
	return bodyOut, nil
}

func (rt *Runtime) evalSeq(e *spec.IRSeq) (stepOutcome, error) {
	last := normalOutcome(UnitVal())
	for i, s := range e.Steps {
		out, err := rt.eval(s)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			return out, nil
		}
		if i < len(e.Steps)-1 {
			if derr := rt.discardTempValue(out.val, s.IRSpan()); derr != nil {
				return stepOutcome{}, derr
			}
		} else {
			last = out
		}
	}
	return last, nil
}

func (rt *Runtime) evalTuple(e *spec.IRTuple) (stepOutcome, error) {
	elems := make([]Value, 0, len(e.Elems))
	for _, el := range e.Elems {
		out, err := rt.eval(el)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			if derr := rt.discardTempValues(elems, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
			return out, nil
		}
		elems = append(elems, out.val)
	}
	return normalOutcome(TupleVal(elems...)), nil
}

func (rt *Runtime) evalList(e *spec.IRList) (stepOutcome, error) {
	elems := make([]Value, 0, len(e.Elems))
	for _, el := range e.Elems {
		out, err := rt.eval(el)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			if derr := rt.discardTempValues(elems, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
			return out, nil
		}
		elems = append(elems, out.val)
	}
	rt.cost.AllocBytes += uint64(len(elems) * 8)
	return normalOutcome(ListVal(elems...)), nil
}

func (rt *Runtime) evalRecord(e *spec.IRRecord) (stepOutcome, error) {
	fields := make(map[string]Value, len(e.Fields))
	staged := make([]Value, 0, len(e.Fields))
	for _, f := range e.Fields {
		out, err := rt.eval(f.Value)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			if derr := rt.discardTempValues(staged, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
			return out, nil
		}
		fields[f.Name] = out.val
		staged = append(staged, out.val)
	}
	rt.cost.AllocBytes += uint64(len(fields) * 8)
	return normalOutcome(RecordVal(fields)), nil
}

func (rt *Runtime) evalCtor(e *spec.IRCtor) (stepOutcome, error) {
	args := make([]Value, 0, len(e.Args))
	for _, a := range e.Args {
		out, err := rt.eval(a)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			if derr := rt.discardTempValues(args, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
			return out, nil
		}
		args = append(args, out.val)
	}
	return normalOutcome(CtorVal(e.Choice, e.Variant, e.Tag, args...)), nil
}

func (rt *Runtime) evalField(e *spec.IRField) (stepOutcome, error) {
	out, err := rt.eval(e.Target)
	if err != nil || out.exit.Tag != spec.ExitNormal {
		return out, err
	}
	v := out.val
	switch v.Kind {
	case ValRecord:
		fv, ok := v.Fields[e.Field]
		if !ok {
			_ = rt.discardTempValue(v, e.Span)
			return stepOutcome{}, spec.NewDiag(spec.ErrRow, e.Span, "missing record field %q", e.Field)
		}
		// Partial moves cannot discard linear sibling fields.
		keys := make([]string, 0, len(v.Fields))
		for k := range v.Fields {
			if k != e.Field {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if derr := rt.discardTempValue(v.Fields[k], e.Span); derr != nil {
				return stepOutcome{}, derr
			}
		}
		return normalOutcome(fv), nil
	case ValTally:
		if v.Tally == nil {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "nil tally")
		}
		switch e.Field {
		case "members", "N":
			return normalOutcome(UintVal(uint64(v.Tally.Members))), nil
		case "received", "R":
			return normalOutcome(UintVal(uint64(v.Tally.Received))), nil
		case "valid", "V":
			return normalOutcome(UintVal(uint64(v.Tally.Valid))), nil
		case "vetoes":
			return normalOutcome(UintVal(uint64(v.Tally.Vetoes))), nil
		default:
			return stepOutcome{}, spec.NewDiag(spec.ErrRow, e.Span, "unknown tally field %q", e.Field)
		}
	case ValHedgePlan:
		if v.HedgePlan == nil {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "nil hedge plan")
		}
		switch e.Field {
		case "arms":
			return normalOutcome(UintVal(v.HedgePlan.Arms)), nil
		case "keep":
			return normalOutcome(UintVal(v.HedgePlan.Keep)), nil
		case "depth":
			return normalOutcome(UintVal(v.HedgePlan.Depth)), nil
		case "nodes":
			return normalOutcome(UintVal(v.HedgePlan.Nodes)), nil
		case "tickets":
			return normalOutcome(UintVal(v.HedgePlan.Tickets)), nil
		default:
			return stepOutcome{}, spec.NewDiag(spec.ErrRow, e.Span, "unknown hedge plan field %q", e.Field)
		}
	default:
		return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "field access %q on non-record %s", e.Field, v.Kind)
	}
}

func (rt *Runtime) evalIf(e *spec.IRIf) (stepOutcome, error) {
	condOut, err := rt.eval(e.Cond)
	if err != nil || condOut.exit.Tag != spec.ExitNormal {
		return condOut, err
	}
	if condOut.val.Kind != ValBool {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "if condition must be Bool, got %s", condOut.val.Kind)
	}
	if condOut.val.Bool {
		return rt.eval(e.Then)
	}
	if e.Else == nil {
		return normalOutcome(UnitVal()), nil
	}
	return rt.eval(e.Else)
}

func (rt *Runtime) evalCase(e *spec.IRCase) (stepOutcome, error) {
	scruts := make([]Value, 0, len(e.Scrutinees))
	for _, s := range e.Scrutinees {
		out, err := rt.eval(s)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			if derr := rt.discardTempValues(scruts, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
			return out, nil
		}
		scruts = append(scruts, out.val)
	}

	for _, arm := range e.Arms {
		if len(arm.Patterns) != len(scruts) {
			continue
		}
		bindings := make(map[string]Value)
		matched := true
		for i, pat := range arm.Patterns {
			if !rt.matchPattern(pat, scruts[i], bindings) {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}

		// Guards are pure and may inspect only copyable bindings; scrutinees stay
		// owned in tempOrigins until the guard succeeds (Chapter 02).
		if arm.Guard != nil {
			guardEnv := newEnvFrame(rt.env)
			for k, v := range bindings {
				if !hasNonReusableOrigin(v) {
					guardEnv.bind(k, v)
				}
			}
			prevEnv := rt.env
			rt.env = guardEnv
			gOut, err := rt.eval(arm.Guard)
			rt.env = prevEnv
			if err != nil {
				return stepOutcome{}, err
			}
			if gOut.exit.Tag != spec.ExitNormal {
				if derr := rt.discardTempValues(scruts, arm.Span); derr != nil {
					return stepOutcome{}, derr
				}
				return gOut, nil
			}
			if gOut.val.Kind != ValBool || !gOut.val.Bool {
				continue
			}
		}

		// Apply explicit pattern-binding metadata if provided.
		for _, pb := range arm.Bindings {
			if bv, ok := bindings[pb.Name]; ok && pb.Origin != "" && bv.Origin == "" && !hasNonReusableOrigin(bv) {
				if pb.Type != nil && pb.Type.Discipline() != spec.UseReusable {
					bv.Origin = pb.Origin
					bv.Discipline = pb.Type.Discipline()
					if err := rt.registerValueOrigins(bv, pb.Name, true, arm.Span); err != nil {
						return stepOutcome{}, err
					}
					bindings[pb.Name] = bv
				}
			}
		}

		// Transfer scrutinee ownership from tempOrigins into armEnv.
		scrutOrigins := make(map[spec.OriginID]int)
		for _, s := range scruts {
			collectValueOrigins(s, scrutOrigins)
		}
		boundOrigins := make(map[spec.OriginID]int)
		armEnv := newEnvFrame(rt.env)
		bindNames := make([]string, 0, len(bindings))
		for k := range bindings {
			bindNames = append(bindNames, k)
		}
		sort.Strings(bindNames)
		for _, k := range bindNames {
			v := bindings[k]
			collectValueOrigins(v, boundOrigins)
			armEnv.bind(k, v)
			walkValue(v, func(cur Value) {
				if cur.Origin != "" {
					if lo, ok := rt.liveOrigins[cur.Origin]; ok {
						lo.owner = k
					}
				}
			})
		}
		for _, s := range scruts {
			rt.releaseTemp(s)
		}

		// Apply explicit arm drops for forfeited affine origins.
		for _, dropOrig := range arm.Dropped {
			if err := rt.dropOrigin(dropOrig, arm.Span); err != nil {
				return stepOutcome{}, err
			}
		}

		// Dispose any scrutinee origins that were matched by wildcards / not bound.
		scrutIDs := make([]spec.OriginID, 0, len(scrutOrigins))
		for id := range scrutOrigins {
			scrutIDs = append(scrutIDs, id)
		}
		sort.Slice(scrutIDs, func(i, j int) bool { return scrutIDs[i] < scrutIDs[j] })
		for _, id := range scrutIDs {
			if boundOrigins[id] > 0 {
				continue
			}
			lo, stillLive := rt.liveOrigins[id]
			if !stillLive {
				continue
			}
			if lo.discipline == spec.UseLinear {
				if !lo.inUsing {
					return stepOutcome{}, spec.NewDiag(spec.ErrUse, arm.Span, "discarded linear origin %q in match pattern", id).WithOrigin(string(id))
				}
				continue
			}
			if err := rt.dropOrigin(id, arm.Span); err != nil {
				return stepOutcome{}, err
			}
		}

		prevEnv := rt.env
		rt.env = armEnv
		if arm.IsRest {
			rt.env = prevEnv
			if ferr := rt.checkFrameExit(armEnv, arm.Span); ferr != nil {
				return stepOutcome{}, ferr
			}
			return normalOutcome(UnitVal()), nil
		}

		bodyOut, err := rt.eval(arm.Body)
		rt.env = prevEnv
		if err != nil {
			return stepOutcome{}, err
		}
		if ferr := rt.checkFrameExit(armEnv, arm.Span); ferr != nil {
			return stepOutcome{}, ferr
		}
		return bodyOut, nil
	}

	_ = rt.discardTempValues(scruts, e.Span)
	return stepOutcome{}, spec.NewDiag(spec.ErrCover, e.Span, "non-exhaustive case match at runtime")
}

func (rt *Runtime) matchPattern(pat spec.Pattern, val Value, bindings map[string]Value) bool {
	if pat == nil {
		return true
	}
	switch p := pat.(type) {
	case *spec.WildPat:
		return true
	case *spec.VarPat:
		if p.Name != "" && p.Name != "_" {
			bindings[p.Name] = val
		}
		return true
	case *spec.LitPat:
		return rt.matchLitExpr(p.Expr, val)
	case *spec.RangePat:
		if val.Kind != ValUint {
			return false
		}
		lo, ok1 := litUint(p.Low)
		hi, ok2 := litUint(p.High)
		if !ok1 || !ok2 {
			return false
		}
		return val.Uint >= lo && val.Uint <= hi
	case *spec.CtorPat:
		if val.Kind != ValCtor {
			return false
		}
		if val.Variant != p.Name {
			return false
		}
		if len(p.Args) != len(val.Elems) {
			return false
		}
		for i, sub := range p.Args {
			if !rt.matchPattern(sub, val.Elems[i], bindings) {
				return false
			}
		}
		return true
	case *spec.TuplePat:
		if val.Kind != ValTuple || len(p.Elems) != len(val.Elems) {
			return false
		}
		for i, sub := range p.Elems {
			if !rt.matchPattern(sub, val.Elems[i], bindings) {
				return false
			}
		}
		return true
	case *spec.ContainsPat:
		if val.Kind != ValString {
			return false
		}
		var phrases []string
		if rt.mod != nil && rt.mod.Phrases != nil {
			phrases = rt.mod.Phrases[p.SetName]
		}
		if len(phrases) == 0 && rt.cfg.Phrases != nil {
			phrases = rt.cfg.Phrases[p.SetName]
		}
		for _, ph := range phrases {
			if strings.Contains(val.Str, ph) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (rt *Runtime) matchLitExpr(expr spec.Expr, val Value) bool {
	switch e := expr.(type) {
	case *spec.BoolLitExpr:
		return val.Kind == ValBool && val.Bool == e.Value
	case *spec.IntLitExpr:
		if val.Kind != ValUint {
			return false
		}
		u, ok := litUint(e)
		return ok && val.Uint == u
	case *spec.StringLitExpr:
		return val.Kind == ValString && val.Str == e.Value
	default:
		return false
	}
}

func litUint(expr spec.Expr) (uint64, bool) {
	if il, ok := expr.(*spec.IntLitExpr); ok {
		if n, _, d := bounds.ParseUnitLiteral(il.Raw, il.Suffix, il.Span); d == nil {
			return n.Uint64(), true
		}
	}
	return 0, false
}

func (rt *Runtime) evalApply(e *spec.IRApply) (stepOutcome, error) {
	// Evaluate callee strictly before arguments (left-to-right, docs/fari4/04-resources.md:36).
	var calleeVal Value
	hasCallee := false
	if e.Callee != nil {
		calOut, err := rt.eval(e.Callee)
		if err != nil || calOut.exit.Tag != spec.ExitNormal {
			return calOut, err
		}
		calleeVal = calOut.val
		hasCallee = true
	}

	args := make([]Value, 0, len(e.Args))
	for _, a := range e.Args {
		out, err := rt.eval(a)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitNormal {
			if derr := rt.discardTempValues(args, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
			if hasCallee {
				if derr := rt.discardTempValue(calleeVal, e.Span); derr != nil {
					return stepOutcome{}, derr
				}
			}
			return out, nil
		}
		args = append(args, out.val)
	}

	if hasCallee {
		return rt.callClosure(calleeVal, args, e.Span)
	}

	ref, ok := rt.refrains[e.FnName]
	if !ok {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unknown refrain %q", e.FnName)
	}
	return rt.callRefrain(ref, args, e.Span)
}

func (rt *Runtime) callClosure(cv Value, args []Value, span spec.Span) (stepOutcome, error) {
	if cv.Kind != ValClosure || cv.Closure == nil {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, span, "cannot call non-closure %s", cv.Kind)
	}
	cl := cv.Closure
	if len(args) != len(cl.Params) {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, span, "closure expects %d args, got %d", len(cl.Params), len(args))
	}
	if cl.Once {
		if cl.Consumed {
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, span, "Once closure called more than once").WithOrigin(string(cv.Origin))
		}
		// Release temp counts for both the closure's origin and its moved captures
		// BEFORE setting Consumed=true (since walkValue skips consumed closures).
		rt.releaseTemp(cv)
		cl.Consumed = true
		if cv.Origin != "" {
			if err := rt.consumeOrigin(cv.Origin, span); err != nil {
				return stepOutcome{}, err
			}
		}
	} else {
		rt.releaseTemp(cv)
	}

	callEnv := newEnvFrame(rt.baseEnv)
	capNames := make([]string, 0, len(cl.Captures))
	for k := range cl.Captures {
		capNames = append(capNames, k)
	}
	sort.Strings(capNames)
	for _, k := range capNames {
		v := cl.Captures[k]
		callEnv.bind(k, v)
		walkValue(v, func(cur Value) {
			if cur.Origin != "" {
				if lo, ok := rt.liveOrigins[cur.Origin]; ok {
					lo.owner = k
				}
			}
		})
	}
	for i, p := range cl.Params {
		callEnv.bind(p.Name, args[i])
		rt.releaseTemp(args[i])
		walkValue(args[i], func(cur Value) {
			if cur.Origin != "" {
				if lo, ok := rt.liveOrigins[cur.Origin]; ok {
					lo.owner = p.Name
				}
			}
		})
	}

	prevEnv := rt.env
	rt.callFrames = append(rt.callFrames, prevEnv)
	rt.env = callEnv
	rt.currentDepth++
	if rt.currentDepth > rt.cost.MaxDepth {
		rt.cost.MaxDepth = rt.currentDepth
	}
	out, err := rt.eval(cl.Body)
	rt.currentDepth--
	rt.env = prevEnv
	rt.callFrames = rt.callFrames[:len(rt.callFrames)-1]
	if err != nil {
		return stepOutcome{}, err
	}
	if ferr := rt.checkFrameExit(callEnv, span); ferr != nil {
		return stepOutcome{}, ferr
	}
	if out.exit.Tag == spec.ExitReturn {
		out.exit = spec.NormalExit()
	}
	return out, nil
}

func (rt *Runtime) callRefrain(ref *spec.RefrainIR, args []Value, span spec.Span) (stepOutcome, error) {
	if len(args) != len(ref.Args) {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, span, "refrain %q expects %d args, got %d", ref.Name, len(ref.Args), len(args))
	}

	// Enforce depth-bounded recursion: D counts allowed body entries on a call
	// chain; entry at depth 0 returns Fallback (W(0)=fallback, docs/fari4/03-bounds.md:76).
	curRecDepth := rt.callDepth[ref.Name]
	if ref.Depth != nil && curRecDepth >= *ref.Depth {
		if derr := rt.discardTempValues(args, span); derr != nil {
			return stepOutcome{}, derr
		}
		return normalOutcome(UintVal(ref.Fallback)), nil
	}

	rt.callDepth[ref.Name] = curRecDepth + 1
	rt.currentDepth++
	if rt.currentDepth > rt.cost.MaxDepth {
		rt.cost.MaxDepth = rt.currentDepth
	}
	defer func() {
		rt.callDepth[ref.Name] = curRecDepth
		rt.currentDepth--
	}()

	callEnv := newEnvFrame(rt.baseEnv)
	for i, p := range ref.Args {
		callEnv.bind(p.Name, args[i])
		rt.releaseTemp(args[i])
		walkValue(args[i], func(cur Value) {
			if cur.Origin != "" {
				if lo, ok := rt.liveOrigins[cur.Origin]; ok {
					lo.owner = p.Name
				}
			}
		})
	}

	prevEnv := rt.env
	rt.callFrames = append(rt.callFrames, prevEnv)
	rt.env = callEnv
	out, err := rt.evalRefrainBody(ref)
	rt.env = prevEnv
	rt.callFrames = rt.callFrames[:len(rt.callFrames)-1]
	if err != nil {
		return stepOutcome{}, err
	}
	if ferr := rt.checkFrameExit(callEnv, span); ferr != nil {
		return stepOutcome{}, ferr
	}
	return out, nil
}

func (rt *Runtime) evalClosure(e *spec.IRClosure) (stepOutcome, error) {
	caps := make(map[string]Value, len(e.Captures))
	for _, c := range e.Captures {
		ent, ok := rt.env.lookup(c.Name)
		if !ok {
			return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "unbound capture %q", c.Name)
		}
		if ent.moved {
			orig, _, _ := firstNonReusableOrigin(ent.val)
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "capture of moved variable %q", c.Name).WithOrigin(string(orig))
		}
		if orig, _, nonReuse := firstNonReusableOrigin(ent.val); nonReuse {
			if !e.Once {
				return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "reusable closure cannot capture non-reusable %q", c.Name).WithOrigin(string(orig))
			}
			if !c.Move {
				return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "Once closure must move-capture non-reusable %q", c.Name).WithOrigin(string(orig))
			}
		}
		if c.Move {
			ent.moved = true
		}
		caps[c.Name] = ent.val
	}
	v := Value{
		Kind: ValClosure,
		Closure: &ClosureVal{
			Once:     e.Once,
			Params:   e.Params,
			Captures: caps,
			Body:     e.Body,
		},
		Label:      spec.PublicLabel(),
		Provenance: ProvenanceSimulated,
	}
	if e.Once {
		v.Discipline = spec.UseLinear
		v.Origin = rt.freshOrigin("once")
		if err := rt.registerOrigin(v.Origin, spec.UseLinear, "<once>", "", "", e.Span); err != nil {
			return stepOutcome{}, err
		}
	}
	// Hold temp counts for both the Once closure's origin and any moved captures.
	rt.holdTemp(v)
	return normalOutcome(v), nil
}

func (rt *Runtime) evalPack(e *spec.IRPack) (stepOutcome, error) {
	out, err := rt.eval(e.Value)
	if err != nil || out.exit.Tag != spec.ExitNormal {
		return out, err
	}
	inner := out.val
	return normalOutcome(Value{
		Kind:       ValExistential,
		Witness:    e.Witness,
		Inner:      &inner,
		Label:      inner.Label,
		Provenance: ProvenanceSimulated,
	}), nil
}

func (rt *Runtime) evalOpen(e *spec.IROpen) (stepOutcome, error) {
	out, err := rt.eval(e.Target)
	if err != nil || out.exit.Tag != spec.ExitNormal {
		return out, err
	}
	if out.val.Kind != ValExistential || out.val.Inner == nil {
		return stepOutcome{}, spec.NewDiag(spec.ErrType, e.Span, "open expects existential pack, got %s", out.val.Kind)
	}
	inner := *out.val.Inner
	if e.Binding == "" || e.Binding == "_" {
		if derr := rt.discardTempValue(out.val, e.Span); derr != nil {
			return stepOutcome{}, derr
		}
		return rt.eval(e.Body)
	}
	childEnv := newEnvFrame(rt.env)
	childEnv.bind(e.Binding, inner)
	rt.releaseTemp(out.val)
	walkValue(inner, func(cur Value) {
		if cur.Origin != "" {
			if lo, ok := rt.liveOrigins[cur.Origin]; ok {
				lo.owner = e.Binding
			}
		}
	})

	prevEnv := rt.env
	rt.env = childEnv
	bodyOut, err := rt.eval(e.Body)
	rt.env = prevEnv
	if err != nil {
		return stepOutcome{}, err
	}
	if ferr := rt.checkFrameExit(childEnv, e.Span); ferr != nil {
		return stepOutcome{}, ferr
	}
	return bodyOut, nil
}

func (rt *Runtime) evalHandle(e *spec.IRHandle) (stepOutcome, error) {
	out, err := rt.eval(e.Body)
	if err != nil {
		return stepOutcome{}, err
	}
	if out.exit.Tag != spec.ExitFail {
		return out, nil
	}
	if len(e.Codes) > 0 {
		matched := false
		for _, c := range e.Codes {
			if c == out.failCode {
				matched = true
				break
			}
		}
		if !matched {
			return out, nil
		}
	}
	return rt.runFailHandler(e.ErrVar, out, e.Handler, e.Span)
}

func (rt *Runtime) runFailHandler(errVar string, failOut stepOutcome, handler spec.ExprIR, span spec.Span) (stepOutcome, error) {
	hEnv := newEnvFrame(rt.env)
	if errVar != "" && errVar != "_" {
		if failOut.failPayload != nil {
			pv := *failOut.failPayload
			hEnv.bind(errVar, pv)
			rt.releaseTemp(pv)
			walkValue(pv, func(cur Value) {
				if cur.Origin != "" {
					if lo, ok := rt.liveOrigins[cur.Origin]; ok {
						lo.owner = errVar
					}
				}
			})
		} else {
			hEnv.bind(errVar, StringVal(failOut.failCode))
		}
	} else if failOut.failPayload != nil {
		if derr := rt.discardTempValue(*failOut.failPayload, span); derr != nil {
			return stepOutcome{}, derr
		}
	}
	prevEnv := rt.env
	rt.env = hEnv
	hOut, err := rt.eval(handler)
	rt.env = prevEnv
	if err != nil {
		return stepOutcome{}, err
	}
	if ferr := rt.checkFrameExit(hEnv, span); ferr != nil {
		return stepOutcome{}, ferr
	}
	return hOut, nil
}

// evalEncore executes Body up to Retries+1 attempts without uint64 wraparound
// (T04-13: encore 2 with 3 recoverable failures executes 3 attempts and invokes Handler once).
func (rt *Runtime) evalEncore(e *spec.IREncore) (stepOutcome, error) {
	var lastFail stepOutcome
	for i := uint64(0); ; i++ {
		if i > 0 {
			rt.cost.Retries++
			msg := fmt.Sprintf("attempt %d", i+1)
			if e.Retries < math.MaxUint64 {
				msg = fmt.Sprintf("attempt %d/%d", i+1, e.Retries+1)
			}
			if err := rt.emitTrace(TraceEvent{
				Kind:    "retry",
				Message: msg,
			}, e.Span); err != nil {
				return stepOutcome{}, err
			}
		}
		out, err := rt.eval(e.Body)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag != spec.ExitFail {
			return out, nil
		}
		if i == e.Retries {
			lastFail = out
			break
		}
		if out.failPayload != nil {
			if derr := rt.discardTempValue(*out.failPayload, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
		}
	}

	// All Retries+1 attempts failed with recoverable failure; run handler once.
	if e.Handler == nil {
		return lastFail, nil
	}
	return rt.runFailHandler(e.ErrVar, lastFail, e.Handler, e.Span)
}

func (rt *Runtime) evalRepeat(e *spec.IRRepeat) (stepOutcome, error) {
	last := normalOutcome(UnitVal())
	for i := uint64(0); i < e.Count; i++ {
		out, err := rt.eval(e.Body)
		if err != nil {
			return stepOutcome{}, err
		}
		if out.exit.Tag == spec.ExitBreak {
			if out.exit.Label == "" || out.exit.Label == e.Label {
				return normalOutcome(UnitVal()), nil
			}
			return out, nil
		}
		if out.exit.Tag != spec.ExitNormal {
			return out, nil
		}
		if i < e.Count-1 {
			if derr := rt.discardTempValue(out.val, e.Span); derr != nil {
				return stepOutcome{}, derr
			}
		} else {
			last = out
		}
	}
	return last, nil
}

// evalUsing binds a resource in a lexical cleanup slot and guarantees reverse-order
// cleanup on all exits for still-live resources (docs/fari4/04-resources.md:61).
// Explicitly completed resources empty the slot and are not cleaned up twice.
func (rt *Runtime) evalUsing(e *spec.IRUsing) (stepOutcome, error) {
	valOut, err := rt.eval(e.Value)
	if err != nil || valOut.exit.Tag != spec.ExitNormal {
		return valOut, err
	}
	v := valOut.val
	if !hasNonReusableOrigin(v) {
		orig := v.Origin
		if orig == "" {
			orig = e.Origin
		}
		if orig == "" {
			orig = rt.freshOrigin("using")
		}
		v.Origin = orig
		if v.Discipline == spec.UseReusable {
			v.Discipline = spec.UseLinear
		}
		if err := rt.registerValueOrigins(v, e.Name, true, e.Span); err != nil {
			return stepOutcome{}, err
		}
		rt.holdTemp(v)
	} else {
		if err := rt.registerValueOrigins(v, e.Name, true, e.Span); err != nil {
			return stepOutcome{}, err
		}
	}
	usingOrigins := rt.markValueInUsing(v, e.Name)

	childEnv := newEnvFrame(rt.env)
	childEnv.bind(e.Name, v)
	rt.releaseTemp(v)

	prevEnv := rt.env
	rt.env = childEnv
	bodyOut, bodyErr := rt.eval(e.Body)
	rt.env = prevEnv
	if bodyErr != nil {
		return stepOutcome{}, bodyErr
	}

	escaped := make(map[spec.OriginID]int)
	if bodyOut.exit.Tag == spec.ExitNormal || bodyOut.exit.Tag == spec.ExitReturn {
		collectValueOrigins(bodyOut.val, escaped)
	}
	if bodyOut.failPayload != nil {
		collectValueOrigins(*bodyOut.failPayload, escaped)
	}

	cleaned := false
	for _, id := range usingOrigins {
		if _, stillLive := rt.liveOrigins[id]; !stillLive {
			continue
		}
		if escaped[id] > 0 {
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "using-managed resource %q cannot escape its scope", id).WithOrigin(string(id))
		}
		delete(rt.liveOrigins, id)
		rt.consumedOrigins[id] = true
		cleaned = true
	}
	if cleaned {
		rt.cost.Cleanups++
		if v.Handle != nil {
			v.Handle.Discharged = true
		}
		if traceErr := rt.emitTrace(TraceEvent{
			Kind:    "cleanup",
			Target:  e.Name,
			Message: fmt.Sprintf("using:%s", e.Name),
		}, e.Span); traceErr != nil {
			return stepOutcome{}, traceErr
		}
	}
	if ferr := rt.checkFrameExit(childEnv, e.Span); ferr != nil {
		return stepOutcome{}, ferr
	}

	return bodyOut, nil
}

func (rt *Runtime) evalScope(e *spec.IRScope) (stepOutcome, error) {
	if e.Issuer != nil {
		out, err := rt.eval(e.Issuer)
		if err != nil || out.exit.Tag != spec.ExitNormal {
			return out, err
		}
		if derr := rt.discardTempValue(out.val, e.Span); derr != nil {
			return stepOutcome{}, derr
		}
	}
	out, err := rt.eval(e.Body)
	if err != nil {
		return stepOutcome{}, err
	}
	if e.Scope != "" {
		// Reject any returned value or failure payload carrying e.Scope (handles, patches, tallies).
		if out.exit.Tag == spec.ExitNormal || out.exit.Tag == spec.ExitReturn {
			if desc, ok := findValueScope(out.val, e.Scope); ok {
				return stepOutcome{}, spec.NewDiag(spec.ErrScope, e.Span, "scoped value %s escapes scope %q", desc, e.Scope).WithOrigin(string(e.Scope))
			}
		}
		if out.failPayload != nil {
			if desc, ok := findValueScope(*out.failPayload, e.Scope); ok {
				return stepOutcome{}, spec.NewDiag(spec.ErrScope, e.Span, "scoped failure payload %s escapes scope %q", desc, e.Scope).WithOrigin(string(e.Scope))
			}
		}
		if rt.cfg.CheckInvariants {
			ids := make([]spec.OriginID, 0, len(rt.liveOrigins))
			for id := range rt.liveOrigins {
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			for _, id := range ids {
				lo := rt.liveOrigins[id]
				if lo.scope != e.Scope {
					continue
				}
				if lo.discipline == spec.UseAffine && lo.circuitOwned {
					// Unanswered circuit questions (affine Answer rights) are legal to drop on scope close.
					delete(rt.liveOrigins, id)
					rt.droppedOrigins[id] = true
					continue
				}
				return stepOutcome{}, spec.NewDiag(spec.ErrScope, e.Span, "resource %q escapes scope %q", id, e.Scope).WithOrigin(string(id))
			}
		}
	}
	return out, nil
}

func (rt *Runtime) evalFail(e *spec.IRFail) (stepOutcome, error) {
	msg := ""
	if e.Message != nil {
		mOut, err := rt.eval(e.Message)
		if err != nil || mOut.exit.Tag != spec.ExitNormal {
			return mOut, err
		}
		if mOut.val.Kind == ValString {
			msg = mOut.val.Str
		} else {
			msg = mOut.val.String()
		}
		if derr := rt.discardTempValue(mOut.val, e.Span); derr != nil {
			return stepOutcome{}, derr
		}
	}
	var payload *Value
	if e.Payload != nil {
		pOut, err := rt.eval(e.Payload)
		if err != nil || pOut.exit.Tag != spec.ExitNormal {
			return pOut, err
		}
		pv := pOut.val
		payload = &pv
	}
	return stepOutcome{
		val:         UnitVal(),
		exit:        spec.FailExit(e.Code),
		failCode:    e.Code,
		failMsg:     msg,
		failPayload: payload,
	}, nil
}

func (rt *Runtime) evalFrameSend(e *spec.IRFrameSend) (stepOutcome, error) {
	var payloadVal *Value
	count := len(e.Glyphs)
	if e.Payload != nil {
		pOut, err := rt.eval(e.Payload)
		if err != nil || pOut.exit.Tag != spec.ExitNormal {
			return pOut, err
		}
		if orig, _, nonReuse := firstNonReusableOrigin(pOut.val); nonReuse {
			return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "cannot send non-reusable origin %q as frame payload", orig).WithOrigin(string(orig))
		}
		pv := pOut.val
		payloadVal = &pv
		if count == 0 {
			switch pv.Kind {
			case ValGlyphWord:
				count = len(pv.Glyphs)
			case ValBytes:
				count = len(pv.Bytes)
			case ValString:
				count = len(pv.Str)
			case ValList:
				count = len(pv.Elems)
			}
		}
	}

	sender := e.Sender
	if sender == "" {
		sender = "a"
	}
	frameID := e.FrameID
	if frameID == "" {
		frameID = rt.freshFrameID()
	}
	ref := e.Ref
	if mapped, ok := rt.frameRefs[frameRefKey{circuit: e.Circuit, ref: ref}]; ok {
		ref = mapped
	}

	chk := rt.circuitChecker(e.Circuit)
	var preErr error
	if err := chk.AcceptVerified(sender, e.Kind, count, ref, frameID, func() error {
		// Verify spent/new origin preconditions BEFORE advancing the admitted prefix.
		if e.SpentAns != "" {
			if rt.consumedOrigins[e.SpentAns] || rt.droppedOrigins[e.SpentAns] {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "duplicate spend of answer origin %q", e.SpentAns).WithOrigin(string(e.SpentAns))
				return preErr
			}
			if _, ok := rt.liveOrigins[e.SpentAns]; !ok {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "spend of unregistered answer origin %q", e.SpentAns).WithOrigin(string(e.SpentAns))
				return preErr
			}
		}
		if e.SpentTil != "" {
			if rt.consumedOrigins[e.SpentTil] || rt.droppedOrigins[e.SpentTil] {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "duplicate spend of stream tail origin %q", e.SpentTil).WithOrigin(string(e.SpentTil))
				return preErr
			}
			if _, ok := rt.liveOrigins[e.SpentTil]; !ok {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "spend of unregistered stream tail origin %q", e.SpentTil).WithOrigin(string(e.SpentTil))
				return preErr
			}
		}
		if e.SpentAns != "" && e.SpentAns == e.SpentTil {
			preErr = spec.NewDiag(spec.ErrUse, e.Span, "duplicate spend of origin %q in single frame", e.SpentAns).WithOrigin(string(e.SpentAns))
			return preErr
		}
		if e.NewAns != "" {
			if e.NewAns == e.SpentAns || e.NewAns == e.SpentTil {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "answer origin %q must be fresh", e.NewAns).WithOrigin(string(e.NewAns))
				return preErr
			}
			if _, ok := rt.liveOrigins[e.NewAns]; ok || rt.consumedOrigins[e.NewAns] || rt.droppedOrigins[e.NewAns] {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "duplicate live answer origin %q", e.NewAns).WithOrigin(string(e.NewAns))
				return preErr
			}
		}
		if e.NewTil != "" {
			if e.NewTil == e.SpentTil || e.NewTil == e.SpentAns || e.NewTil == e.NewAns {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "stream tail origin %q must be fresh", e.NewTil).WithOrigin(string(e.NewTil))
				return preErr
			}
			if _, ok := rt.liveOrigins[e.NewTil]; ok || rt.consumedOrigins[e.NewTil] || rt.droppedOrigins[e.NewTil] {
				preErr = spec.NewDiag(spec.ErrUse, e.Span, "duplicate live stream tail origin %q", e.NewTil).WithOrigin(string(e.NewTil))
				return preErr
			}
		}
		return nil
	}); err != nil {
		if preErr != nil {
			return stepOutcome{}, preErr
		}
		return stepOutcome{}, spec.NewDiag(spec.ErrProtocol, e.Span, "simulated frame grammar rejected (%s %s): %v", sender, e.Kind, err)
	}

	if e.SpentAns != "" {
		if err := rt.consumeOrigin(e.SpentAns, e.Span); err != nil {
			return stepOutcome{}, err
		}
	}
	if e.SpentTil != "" {
		if err := rt.consumeOrigin(e.SpentTil, e.Span); err != nil {
			return stepOutcome{}, err
		}
	}
	if e.NewAns != "" {
		if err := rt.registerOrigin(e.NewAns, spec.UseAffine, "<answer>", e.Circuit, "answer", e.Span); err != nil {
			return stepOutcome{}, err
		}
		rt.liveOrigins[e.NewAns].circuitOwned = true
	}
	if e.NewTil != "" {
		if err := rt.registerOrigin(e.NewTil, spec.UseLinear, "<stream>", e.Circuit, "part", e.Span); err != nil {
			return stepOutcome{}, err
		}
		rt.liveOrigins[e.NewTil].circuitOwned = true
	}
	if e.Target != "" {
		rt.frameRefs[frameRefKey{circuit: e.Circuit, ref: e.Target}] = frameID
	}

	rt.cost.FramesSent++
	if err := rt.emitTrace(TraceEvent{
		Kind:      "frame",
		Target:    e.Target,
		Circuit:   e.Circuit,
		Sender:    sender,
		FrameKind: e.Kind,
		FrameID:   frameID,
		Ref:       ref,
		Glyphs:    append([]uint16(nil), e.Glyphs...),
		Payload:   payloadVal,
	}, e.Span); err != nil {
		return stepOutcome{}, err
	}

	return normalOutcome(StringVal(frameID)), nil
}

func (rt *Runtime) evalServe(e *spec.IRServe) (stepOutcome, error) {
	out, err := rt.eval(e.Value)
	if err != nil || out.exit.Tag != spec.ExitNormal {
		return out, err
	}
	if orig, _, nonReuse := firstNonReusableOrigin(out.val); nonReuse {
		return stepOutcome{}, spec.NewDiag(spec.ErrUse, e.Span, "cannot serve non-reusable origin %q", orig).WithOrigin(string(orig))
	}
	v := out.val
	rt.served[e.Route] = v
	if err := rt.emitTrace(TraceEvent{
		Kind:    "serve",
		Route:   e.Route,
		Payload: &v,
	}, e.Span); err != nil {
		return stepOutcome{}, err
	}
	return normalOutcome(v), nil
}
