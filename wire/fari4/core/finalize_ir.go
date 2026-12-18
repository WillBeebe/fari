package core

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (c *checker) checkScopeSmuggleIR(ir spec.ExprIR, scopeID spec.ScopeID) {
	if ir == nil || scopeID == "" {
		return
	}
	checkVal := func(v spec.ExprIR) {
		if v == nil {
			return
		}
		if pk, ok := v.(*spec.IRPack); ok {
			if pk.Witness.Kind.Tag == spec.KindScope && pk.Witness.Scope == scopeID {
				c.addDiag(spec.NewDiag(
					spec.ErrScope,
					pk.Span,
					"existential package cannot smuggle live scope %s outside its lifetime",
					scopeID,
				))
			}
			if cl, okC := pk.Value.(*spec.IRClosure); okC {
				for _, capItem := range cl.Captures {
					if sc, has := typeScopeID(capItem.Type); has && sc == scopeID {
						c.addDiag(spec.NewDiag(
							spec.ErrScope,
							cl.Span,
							"existential closure capturing %s resource %q cannot escape scope %s",
							capItem.Type, capItem.Name, scopeID,
						))
					}
				}
			}
		}
		if cl, ok := v.(*spec.IRClosure); ok {
			for _, capItem := range cl.Captures {
				if sc, has := typeScopeID(capItem.Type); has && sc == scopeID {
					c.addDiag(spec.NewDiag(
						spec.ErrScope,
						cl.Span,
						"closure capturing %s resource %q cannot escape scope %s",
						capItem.Type, capItem.Name, scopeID,
					))
				}
			}
		}
	}
	checkVal(ir)
	switch e := ir.(type) {
	case *spec.IRReturn:
		checkVal(e.Value)
		c.checkScopeSmuggleIR(e.Value, scopeID)
	case *spec.IRLet:
		c.checkScopeSmuggleIR(e.Body, scopeID)
	case *spec.IRSeq:
		if len(e.Steps) > 0 {
			for _, st := range e.Steps {
				if ret, ok := st.(*spec.IRReturn); ok {
					checkVal(ret.Value)
					c.checkScopeSmuggleIR(ret.Value, scopeID)
				}
			}
			c.checkScopeSmuggleIR(e.Steps[len(e.Steps)-1], scopeID)
		}
	case *spec.IRIf:
		c.checkScopeSmuggleIR(e.Then, scopeID)
		c.checkScopeSmuggleIR(e.Else, scopeID)
	case *spec.IRCase:
		for _, a := range e.Arms {
			c.checkScopeSmuggleIR(a.Body, scopeID)
		}
	case *spec.IRCoerce:
		checkVal(e.Value)
	}
}

func (c *checker) checkReturnSkolemEscape(ir spec.ExprIR, skName string, isScope bool) {
	if ir == nil {
		return
	}
	switch e := ir.(type) {
	case *spec.IRReturn:
		if e.Value != nil && containsStaticName(e.Value.IRType(), skName) {
			code := spec.ErrEscape
			if isScope {
				code = spec.ErrScope
			}
			c.addDiag(spec.NewDiag(code, e.Span, "existential witness %q escapes via return of type %s", skName, e.Value.IRType()))
		}
	case *spec.IRLet:
		c.checkReturnSkolemEscape(e.Value, skName, isScope)
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			c.checkReturnSkolemEscape(s, skName, isScope)
		}
	case *spec.IRIf:
		c.checkReturnSkolemEscape(e.Then, skName, isScope)
		c.checkReturnSkolemEscape(e.Else, skName, isScope)
	case *spec.IRCase:
		for _, a := range e.Arms {
			c.checkReturnSkolemEscape(a.Body, skName, isScope)
		}
	}
}

// finalizeIR walks the elaborated ANF IR, replacing every solved TMeta with its
// concrete solution and emitting F4-INFER if any unsolved meta remains (AC 9).
func (c *checker) finalizeIR(ir spec.ExprIR, k *staticEnv) spec.ExprIR {
	if ir == nil {
		return nil
	}
	res := func(t spec.Type, sp spec.Span) spec.Type {
		rt := c.resolveType(t, k)
		if containsUnsolvedMeta(rt) {
			c.addDiag(spec.NewDiag(spec.ErrInfer, sp, "unsolved type inference unknown in %s", rt))
		}
		return rt
	}
	switch e := ir.(type) {
	case *spec.IRConst:
		e.Type = res(e.Type, e.Span)
	case *spec.IRVar:
		e.Type = res(e.Type, e.Span)
	case *spec.IRMove:
		e.Type = res(e.Type, e.Span)
	case *spec.IRCopy:
		e.Type = res(e.Type, e.Span)
	case *spec.IRDrop:
		e.Type = res(e.Type, e.Span)
	case *spec.IRLet:
		e.BindTy = res(e.BindTy, e.Span)
		e.Value = c.finalizeIR(e.Value, k)
		e.Body = c.finalizeIR(e.Body, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRSeq:
		for i := range e.Steps {
			e.Steps[i] = c.finalizeIR(e.Steps[i], k)
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRTuple:
		for i := range e.Elems {
			e.Elems[i] = c.finalizeIR(e.Elems[i], k)
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRList:
		for i := range e.Elems {
			e.Elems[i] = c.finalizeIR(e.Elems[i], k)
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRRecord:
		for i := range e.Fields {
			e.Fields[i].Value = c.finalizeIR(e.Fields[i].Value, k)
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRCtor:
		for i := range e.Args {
			e.Args[i] = c.finalizeIR(e.Args[i], k)
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRField:
		e.Target = c.finalizeIR(e.Target, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRCase:
		for i := range e.Scrutinees {
			e.Scrutinees[i] = c.finalizeIR(e.Scrutinees[i], k)
		}
		for i := range e.Arms {
			e.Arms[i].Guard = c.finalizeIR(e.Arms[i].Guard, k)
			e.Arms[i].Body = c.finalizeIR(e.Arms[i].Body, k)
			for j := range e.Arms[i].Bindings {
				e.Arms[i].Bindings[j].Type = res(e.Arms[i].Bindings[j].Type, e.Arms[i].Span)
			}
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRIf:
		e.Cond = c.finalizeIR(e.Cond, k)
		e.Then = c.finalizeIR(e.Then, k)
		e.Else = c.finalizeIR(e.Else, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRApply:
		e.Callee = c.finalizeIR(e.Callee, k)
		for i := range e.TypeArgs {
			e.TypeArgs[i] = c.resolveStaticVal(e.TypeArgs[i], k)
		}
		for i := range e.Args {
			e.Args[i] = c.finalizeIR(e.Args[i], k)
		}
		e.Effects = c.resolveEffectRowVal(e.Effects)
		e.Type = res(e.Type, e.Span)
	case *spec.IRPrim:
		for i := range e.TypeArgs {
			e.TypeArgs[i] = c.resolveStaticVal(e.TypeArgs[i], k)
		}
		for i := range e.Args {
			e.Args[i] = c.finalizeIR(e.Args[i], k)
		}
		e.Effects = c.resolveEffectRowVal(e.Effects)
		e.Type = res(e.Type, e.Span)
	case *spec.IRClosure:
		for i := range e.Params {
			e.Params[i].Type = res(e.Params[i].Type, e.Params[i].Span)
		}
		for i := range e.Captures {
			e.Captures[i].Type = res(e.Captures[i].Type, e.Span)
		}
		e.Body = c.finalizeIR(e.Body, k)
		e.Effects = c.resolveEffectRowVal(e.Effects)
		e.Type = res(e.Type, e.Span)
	case *spec.IRPack:
		e.Witness = c.resolveStaticVal(e.Witness, k)
		e.Value = c.finalizeIR(e.Value, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IROpen:
		e.Target = c.finalizeIR(e.Target, k)
		e.Body = c.finalizeIR(e.Body, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRHandle:
		e.Body = c.finalizeIR(e.Body, k)
		e.Handler = c.finalizeIR(e.Handler, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IREncore:
		e.Body = c.finalizeIR(e.Body, k)
		e.Handler = c.finalizeIR(e.Handler, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRRepeat:
		e.Body = c.finalizeIR(e.Body, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRUsing:
		e.Value = c.finalizeIR(e.Value, k)
		e.Body = c.finalizeIR(e.Body, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRScope:
		e.Issuer = c.finalizeIR(e.Issuer, k)
		e.Body = c.finalizeIR(e.Body, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRReturn:
		e.Value = c.finalizeIR(e.Value, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRBreak:
		e.Type = res(e.Type, e.Span)
	case *spec.IRFail:
		e.Message = c.finalizeIR(e.Message, k)
		e.Payload = c.finalizeIR(e.Payload, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRAbort:
		e.Type = res(e.Type, e.Span)
	case *spec.IRCoerce:
		e.Value = c.finalizeIR(e.Value, k)
		e.From = res(e.From, e.Span)
		e.To = res(e.To, e.Span)
	case *spec.IRFrameSend:
		e.Payload = c.finalizeIR(e.Payload, k)
		e.Type = res(e.Type, e.Span)
	case *spec.IRServe:
		e.Value = c.finalizeIR(e.Value, k)
		e.Type = res(e.Type, e.Span)
	}
	return ir
}
