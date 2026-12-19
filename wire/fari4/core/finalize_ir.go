package core

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (c *checker) checkScopeSmuggleIR(ir spec.ExprIR, scopeID spec.ScopeID) {
	checkScopeSmuggleWalk(ir, scopeID, map[string]bool{}, true, "", c.addDiag)
}

// checkScopeSmuggleWalk walks container and control IR nodes for both Check and
// Recheck, rejecting any existential pack or closure capturing scopeID that escapes
// via direct result, container literal, let-bound alias, return, or fail payload,
// while permitting purely local closures used inside the scope.
func checkScopeSmuggleWalk(
	ir spec.ExprIR,
	scopeID spec.ScopeID,
	smuggled map[string]bool,
	escaping bool,
	prefix string,
	addDiag func(*spec.Diag),
) {
	if ir == nil || scopeID == "" {
		return
	}
	switch e := ir.(type) {
	case *spec.IRPack:
		if escaping && e.Witness.Kind.Tag == spec.KindScope && e.Witness.Scope == scopeID {
			addDiag(spec.NewDiag(
				spec.ErrScope,
				e.Span,
				"%sexistential package cannot smuggle live scope %s outside its lifetime",
				prefix, scopeID,
			))
		}
		checkScopeSmuggleWalk(e.Value, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IRClosure:
		if escaping {
			for _, capItem := range e.Captures {
				if containsStaticName(capItem.Type, string(scopeID)) || smuggled[capItem.Name] {
					addDiag(spec.NewDiag(
						spec.ErrScope,
						e.Span,
						"%sclosure capturing %s resource %q cannot escape scope %s",
						prefix, capItem.Type, capItem.Name, scopeID,
					))
				}
			}
			closureSmuggled := cloneSmuggledWithoutParams(smuggled, e.Params)
			checkScopeSmuggleWalk(e.Body, scopeID, closureSmuggled, true, prefix, addDiag)
		}
	case *spec.IRVar:
		if escaping && smuggled[e.Name] {
			addDiag(spec.NewDiag(spec.ErrScope, e.Span, "%svalue %q smuggling scope %s cannot escape scope %s", prefix, e.Name, scopeID, scopeID))
		}
	case *spec.IRCopy:
		if escaping && smuggled[e.Name] {
			addDiag(spec.NewDiag(spec.ErrScope, e.Span, "%svalue %q smuggling scope %s cannot escape scope %s", prefix, e.Name, scopeID, scopeID))
		}
	case *spec.IRMove:
		if escaping && smuggled[e.Name] {
			addDiag(spec.NewDiag(spec.ErrScope, e.Span, "%svalue %q smuggling scope %s cannot escape scope %s", prefix, e.Name, scopeID, scopeID))
		}
	case *spec.IRReturn:
		checkScopeSmuggleWalk(e.Value, scopeID, smuggled, true, prefix, addDiag)
	case *spec.IRLet:
		checkScopeSmuggleWalk(e.Value, scopeID, smuggled, false, prefix, addDiag)
		nextSmuggled := make(map[string]bool, len(smuggled)+1)
		for k, v := range smuggled {
			nextSmuggled[k] = v
		}
		if exprSmugglesScope(e.Value, scopeID, smuggled) {
			nextSmuggled[e.Name] = true
		} else {
			delete(nextSmuggled, e.Name)
		}
		checkScopeSmuggleWalk(e.Body, scopeID, nextSmuggled, escaping, prefix, addDiag)
	case *spec.IRSeq:
		for i, st := range e.Steps {
			isLast := i == len(e.Steps)-1
			checkScopeSmuggleWalk(st, scopeID, smuggled, escaping && isLast, prefix, addDiag)
		}
	case *spec.IRIf:
		checkScopeSmuggleWalk(e.Cond, scopeID, smuggled, false, prefix, addDiag)
		checkScopeSmuggleWalk(e.Then, scopeID, smuggled, escaping, prefix, addDiag)
		checkScopeSmuggleWalk(e.Else, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IRCase:
		scrutSmuggles := false
		for _, sc := range e.Scrutinees {
			checkScopeSmuggleWalk(sc, scopeID, smuggled, false, prefix, addDiag)
			if exprSmugglesScope(sc, scopeID, smuggled) {
				scrutSmuggles = true
			}
		}
		for _, a := range e.Arms {
			checkScopeSmuggleWalk(a.Guard, scopeID, smuggled, false, prefix, addDiag)
			armSmuggled := smuggled
			if len(a.Bindings) > 0 {
				armSmuggled = make(map[string]bool, len(smuggled)+len(a.Bindings))
				for k, v := range smuggled {
					armSmuggled[k] = v
				}
				for _, b := range a.Bindings {
					if scrutSmuggles && !isScopeInertPrim(b.Type) {
						armSmuggled[b.Name] = true
					} else {
						delete(armSmuggled, b.Name)
					}
				}
			}
			checkScopeSmuggleWalk(a.Body, scopeID, armSmuggled, escaping, prefix, addDiag)
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			checkScopeSmuggleWalk(el, scopeID, smuggled, escaping, prefix, addDiag)
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			checkScopeSmuggleWalk(el, scopeID, smuggled, escaping, prefix, addDiag)
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			checkScopeSmuggleWalk(f.Value, scopeID, smuggled, escaping, prefix, addDiag)
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			checkScopeSmuggleWalk(a, scopeID, smuggled, escaping, prefix, addDiag)
		}
	case *spec.IRField:
		checkScopeSmuggleWalk(e.Target, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IRCoerce:
		checkScopeSmuggleWalk(e.Value, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IRApply:
		argEsc := escaping && !isScopeInertPrim(e.IRType())
		checkScopeSmuggleWalk(e.Callee, scopeID, smuggled, false, prefix, addDiag)
		for _, a := range e.Args {
			checkScopeSmuggleWalk(a, scopeID, smuggled, argEsc, prefix, addDiag)
		}
	case *spec.IRPrim:
		argEsc := escaping && !isScopeInertPrim(e.IRType())
		for _, a := range e.Args {
			checkScopeSmuggleWalk(a, scopeID, smuggled, argEsc, prefix, addDiag)
		}
	case *spec.IROpen:
		checkScopeSmuggleWalk(e.Target, scopeID, smuggled, false, prefix, addDiag)
		openSmuggled := smuggled
		if e.Binding != "" {
			openSmuggled = make(map[string]bool, len(smuggled)+1)
			for k, v := range smuggled {
				openSmuggled[k] = v
			}
			if exprSmugglesScope(e.Target, scopeID, smuggled) {
				openSmuggled[e.Binding] = true
			} else {
				delete(openSmuggled, e.Binding)
			}
		}
		checkScopeSmuggleWalk(e.Body, scopeID, openSmuggled, escaping, prefix, addDiag)
	case *spec.IRHandle:
		checkScopeSmuggleWalk(e.Body, scopeID, smuggled, escaping, prefix, addDiag)
		checkScopeSmuggleWalk(e.Handler, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IREncore:
		checkScopeSmuggleWalk(e.Body, scopeID, smuggled, escaping, prefix, addDiag)
		checkScopeSmuggleWalk(e.Handler, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IRRepeat:
		checkScopeSmuggleWalk(e.Body, scopeID, smuggled, false, prefix, addDiag)
	case *spec.IRUsing:
		checkScopeSmuggleWalk(e.Value, scopeID, smuggled, false, prefix, addDiag)
		checkScopeSmuggleWalk(e.Body, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IRScope:
		checkScopeSmuggleWalk(e.Issuer, scopeID, smuggled, false, prefix, addDiag)
		checkScopeSmuggleWalk(e.Body, scopeID, smuggled, escaping, prefix, addDiag)
	case *spec.IRFail:
		checkScopeSmuggleWalk(e.Message, scopeID, smuggled, false, prefix, addDiag)
		checkScopeSmuggleWalk(e.Payload, scopeID, smuggled, true, prefix, addDiag)
	case *spec.IRFrameSend:
		checkScopeSmuggleWalk(e.Payload, scopeID, smuggled, false, prefix, addDiag)
	case *spec.IRServe:
		checkScopeSmuggleWalk(e.Value, scopeID, smuggled, false, prefix, addDiag)
	}
}

func exprSmugglesScope(ir spec.ExprIR, scopeID spec.ScopeID, smuggled map[string]bool) bool {
	if ir == nil {
		return false
	}
	switch e := ir.(type) {
	case *spec.IRPack:
		if e.Witness.Kind.Tag == spec.KindScope && e.Witness.Scope == scopeID {
			return true
		}
		return exprSmugglesScope(e.Value, scopeID, smuggled)
	case *spec.IRClosure:
		for _, cp := range e.Captures {
			if containsStaticName(cp.Type, string(scopeID)) || smuggled[cp.Name] {
				return true
			}
		}
		return exprSmugglesScope(e.Body, scopeID, cloneSmuggledWithoutParams(smuggled, e.Params))
	case *spec.IRVar:
		return smuggled[e.Name]
	case *spec.IRCopy:
		return smuggled[e.Name]
	case *spec.IRMove:
		return smuggled[e.Name]
	case *spec.IRTuple:
		for _, el := range e.Elems {
			if exprSmugglesScope(el, scopeID, smuggled) {
				return true
			}
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			if exprSmugglesScope(el, scopeID, smuggled) {
				return true
			}
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			if exprSmugglesScope(f.Value, scopeID, smuggled) {
				return true
			}
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			if exprSmugglesScope(a, scopeID, smuggled) {
				return true
			}
		}
	case *spec.IRField:
		return exprSmugglesScope(e.Target, scopeID, smuggled)
	case *spec.IRCoerce:
		return exprSmugglesScope(e.Value, scopeID, smuggled)
	case *spec.IRLet:
		next := make(map[string]bool, len(smuggled)+1)
		for k, v := range smuggled {
			next[k] = v
		}
		if exprSmugglesScope(e.Value, scopeID, smuggled) {
			next[e.Name] = true
		} else {
			delete(next, e.Name)
		}
		return exprSmugglesScope(e.Body, scopeID, next)
	case *spec.IRSeq:
		if len(e.Steps) > 0 {
			return exprSmugglesScope(e.Steps[len(e.Steps)-1], scopeID, smuggled)
		}
	case *spec.IRIf:
		return exprSmugglesScope(e.Then, scopeID, smuggled) || exprSmugglesScope(e.Else, scopeID, smuggled)
	case *spec.IRCase:
		scrutSmuggles := false
		for _, sc := range e.Scrutinees {
			if exprSmugglesScope(sc, scopeID, smuggled) {
				scrutSmuggles = true
				break
			}
		}
		for _, a := range e.Arms {
			armSmuggled := smuggled
			if len(a.Bindings) > 0 {
				armSmuggled = make(map[string]bool, len(smuggled)+len(a.Bindings))
				for k, v := range smuggled {
					armSmuggled[k] = v
				}
				for _, b := range a.Bindings {
					if scrutSmuggles && !isScopeInertPrim(b.Type) {
						armSmuggled[b.Name] = true
					} else {
						delete(armSmuggled, b.Name)
					}
				}
			}
			if exprSmugglesScope(a.Body, scopeID, armSmuggled) {
				return true
			}
		}
	case *spec.IROpen:
		openSmuggled := smuggled
		if e.Binding != "" {
			openSmuggled = make(map[string]bool, len(smuggled)+1)
			for k, v := range smuggled {
				openSmuggled[k] = v
			}
			if exprSmugglesScope(e.Target, scopeID, smuggled) {
				openSmuggled[e.Binding] = true
			} else {
				delete(openSmuggled, e.Binding)
			}
		}
		return exprSmugglesScope(e.Body, scopeID, openSmuggled)
	case *spec.IRApply:
		if !isScopeInertPrim(e.IRType()) {
			for _, a := range e.Args {
				if exprSmugglesScope(a, scopeID, smuggled) {
					return true
				}
			}
		}
	case *spec.IRPrim:
		if !isScopeInertPrim(e.IRType()) {
			for _, a := range e.Args {
				if exprSmugglesScope(a, scopeID, smuggled) {
					return true
				}
			}
		}
	case *spec.IRHandle:
		return exprSmugglesScope(e.Body, scopeID, smuggled) || exprSmugglesScope(e.Handler, scopeID, smuggled)
	case *spec.IREncore:
		return exprSmugglesScope(e.Body, scopeID, smuggled) || exprSmugglesScope(e.Handler, scopeID, smuggled)
	case *spec.IRUsing:
		return exprSmugglesScope(e.Body, scopeID, smuggled)
	case *spec.IRScope:
		return exprSmugglesScope(e.Body, scopeID, smuggled)
	}
	return false
}

func cloneSmuggledWithoutParams(smuggled map[string]bool, params []spec.ParamIR) map[string]bool {
	out := make(map[string]bool, len(smuggled))
	for k, v := range smuggled {
		out[k] = v
	}
	for _, p := range params {
		delete(out, p.Name)
	}
	return out
}

func isScopeInertPrim(t spec.Type) bool {
	if t == nil {
		return false
	}
	in := unwrapNoLabel(spec.Deref(t))
	switch in.(type) {
	case *spec.TPrim, *spec.TQuantity, *spec.TFin, *spec.TBytes:
		return true
	}
	return false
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
		c.checkReturnSkolemEscape(e.Value, skName, isScope)
	case *spec.IRLet:
		c.checkReturnSkolemEscape(e.Value, skName, isScope)
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			c.checkReturnSkolemEscape(s, skName, isScope)
		}
	case *spec.IRIf:
		c.checkReturnSkolemEscape(e.Cond, skName, isScope)
		c.checkReturnSkolemEscape(e.Then, skName, isScope)
		c.checkReturnSkolemEscape(e.Else, skName, isScope)
	case *spec.IRCase:
		for _, sc := range e.Scrutinees {
			c.checkReturnSkolemEscape(sc, skName, isScope)
		}
		for _, a := range e.Arms {
			c.checkReturnSkolemEscape(a.Guard, skName, isScope)
			c.checkReturnSkolemEscape(a.Body, skName, isScope)
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			c.checkReturnSkolemEscape(el, skName, isScope)
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			c.checkReturnSkolemEscape(el, skName, isScope)
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			c.checkReturnSkolemEscape(f.Value, skName, isScope)
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			c.checkReturnSkolemEscape(a, skName, isScope)
		}
	case *spec.IRField:
		c.checkReturnSkolemEscape(e.Target, skName, isScope)
	case *spec.IRApply:
		c.checkReturnSkolemEscape(e.Callee, skName, isScope)
		for _, a := range e.Args {
			c.checkReturnSkolemEscape(a, skName, isScope)
		}
	case *spec.IRPrim:
		for _, a := range e.Args {
			c.checkReturnSkolemEscape(a, skName, isScope)
		}
	case *spec.IRPack:
		c.checkReturnSkolemEscape(e.Value, skName, isScope)
	case *spec.IROpen:
		c.checkReturnSkolemEscape(e.Target, skName, isScope)
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
	case *spec.IRHandle:
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
		c.checkReturnSkolemEscape(e.Handler, skName, isScope)
	case *spec.IREncore:
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
		c.checkReturnSkolemEscape(e.Handler, skName, isScope)
	case *spec.IRRepeat:
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
	case *spec.IRUsing:
		c.checkReturnSkolemEscape(e.Value, skName, isScope)
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
	case *spec.IRScope:
		c.checkReturnSkolemEscape(e.Issuer, skName, isScope)
		c.checkReturnSkolemEscape(e.Body, skName, isScope)
	case *spec.IRCoerce:
		c.checkReturnSkolemEscape(e.Value, skName, isScope)
	case *spec.IRFail:
		c.checkReturnSkolemEscape(e.Message, skName, isScope)
		c.checkReturnSkolemEscape(e.Payload, skName, isScope)
	case *spec.IRFrameSend:
		c.checkReturnSkolemEscape(e.Payload, skName, isScope)
	case *spec.IRServe:
		c.checkReturnSkolemEscape(e.Value, skName, isScope)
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
			if staticValHasMeta(e.TypeArgs[i]) {
				c.addDiag(spec.NewDiag(spec.ErrInfer, e.Span, "unsolved static argument meta in %s", e.TypeArgs[i]))
			}
		}
		for i := range e.Args {
			e.Args[i] = c.finalizeIR(e.Args[i], k)
		}
		e.Effects = c.resolveEffectRowVal(e.Effects)
		if effHasMeta(e.Effects) {
			c.addDiag(spec.NewDiag(spec.ErrInfer, e.Span, "unsolved effect meta in %s", e.Effects))
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRPrim:
		for i := range e.TypeArgs {
			e.TypeArgs[i] = c.resolveStaticVal(e.TypeArgs[i], k)
			if staticValHasMeta(e.TypeArgs[i]) {
				c.addDiag(spec.NewDiag(spec.ErrInfer, e.Span, "unsolved static argument meta in %s", e.TypeArgs[i]))
			}
		}
		for i := range e.Args {
			e.Args[i] = c.finalizeIR(e.Args[i], k)
		}
		e.Effects = c.resolveEffectRowVal(e.Effects)
		if effHasMeta(e.Effects) {
			c.addDiag(spec.NewDiag(spec.ErrInfer, e.Span, "unsolved effect meta in %s", e.Effects))
		}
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
		if effHasMeta(e.Effects) {
			c.addDiag(spec.NewDiag(spec.ErrInfer, e.Span, "unsolved effect meta in %s", e.Effects))
		}
		e.Type = res(e.Type, e.Span)
	case *spec.IRPack:
		e.Witness = c.resolveStaticVal(e.Witness, k)
		if staticValHasMeta(e.Witness) {
			c.addDiag(spec.NewDiag(spec.ErrInfer, e.Span, "unsolved existential witness meta in %s", e.Witness))
		}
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
