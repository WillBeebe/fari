package ui

import "github.com/WillBeebe/fari/wire/fari5app/ir"

// projectProgramForUI constructs the transitive projection of prog rooted at the
// selected UISpec. It preserves spec verbatim (including its Interactive flag,
// streams, stylesheets, components, handlers, and VNodes) and retains every
// TypeDecl, FuncDecl, EffectDecl, and ActorDecl transitively reachable from spec
// while omitting unrelated non-UI declarations (other UIs, P4 services/workflows/
// stores/protocols/CLIs/clients, state machines, supervisors, and P7 scenarios/
// properties/generators).
//
// Because all reachable declarations remain intact with their original source
// spans, caps.Admit(projected, target) enforces every target capability, type,
// effect, operation, and VNode restriction fail-closed at exact spans.
func projectProgramForUI(prog *ir.Program, spec ir.UISpec) *ir.Program {
	if prog == nil {
		return nil
	}
	p := &uiProjector{
		prog:        prog,
		types:       make(map[string]bool),
		funcs:       make(map[string]bool),
		effects:     make(map[string]bool),
		actors:      make(map[string]bool),
		seenTypePtr: make(map[*ir.Type]bool),
	}
	p.walkUISpec(spec)

	projected := &ir.Program{
		ABI:      prog.ABI,
		Edition:  prog.Edition,
		Module:   prog.Module,
		Source:   prog.Source,
		Profile:  prog.Profile,
		Imports:  prog.Imports,
		UIs:      []ir.UISpec{spec},
		Metadata: prog.Metadata,
	}
	for _, td := range prog.Types {
		if p.types[td.Name] {
			projected.Types = append(projected.Types, td)
		}
	}
	for _, fn := range prog.Functions {
		if p.funcs[fn.Name] {
			projected.Functions = append(projected.Functions, fn)
		}
	}
	for _, ef := range prog.Effects {
		if p.effects[ef.Name] {
			projected.Effects = append(projected.Effects, ef)
		}
	}
	for _, act := range prog.Actors {
		if p.actors[act.Name] {
			projected.Actors = append(projected.Actors, act)
		}
	}
	return projected
}

type uiProjector struct {
	prog        *ir.Program
	types       map[string]bool
	funcs       map[string]bool
	effects     map[string]bool
	actors      map[string]bool
	seenTypePtr map[*ir.Type]bool
}

func (p *uiProjector) walkUISpec(spec ir.UISpec) {
	for _, st := range spec.Streams {
		p.walkType(st.EventType)
	}
	for _, comp := range spec.Components {
		p.walkType(comp.StateType)
		p.walkType(comp.EventType)
		for _, prop := range comp.Props {
			p.walkType(prop.Type)
		}
		p.walkExpr(comp.InitExpr)
		for _, d := range comp.Derived {
			p.walkType(d.ResultType)
			p.walkExpr(d.Expr)
		}
		for _, h := range comp.Handlers {
			p.walkType(h.ParamType)
			for _, eff := range h.Effects {
				p.markEffect(eff)
			}
			p.walkExpr(h.Body)
		}
		p.walkVNode(comp.View)
	}
}

func (p *uiProjector) walkVNode(n *ir.VNodeSpec) {
	if n == nil {
		return
	}
	for _, e := range []*ir.Expr{n.Expr, n.Cond, n.KeyExpr, n.ItemsExpr} {
		p.walkExpr(e)
	}
	for _, ae := range n.Attrs {
		p.walkExpr(ae)
	}
	if n.Table != nil {
		p.walkExpr(n.Table.RowsExpr)
		p.walkExpr(n.Table.RowKeyExpr)
		for _, col := range n.Table.Columns {
			p.walkExpr(col.Cell)
		}
	}
	if n.Dialog != nil {
		p.walkExpr(n.Dialog.OpenExpr)
		for _, ch := range n.Dialog.Children {
			p.walkVNode(ch)
		}
	}
	if n.Form != nil {
		for _, f := range n.Form.Fields {
			p.walkType(f.ValueType)
			if f.ValidatorFn != "" {
				p.markFunc(f.ValidatorFn)
			}
		}
	}
	if n.VirtualList != nil {
		p.walkExpr(n.VirtualList.ItemsExpr)
		p.walkExpr(n.VirtualList.KeyExpr)
		p.walkVNode(n.VirtualList.Template)
	}
	if n.SVG != nil {
		for _, ch := range n.SVG.Elements {
			p.walkVNode(ch)
		}
	}
	if n.Canvas != nil {
		p.walkExpr(n.Canvas.DrawExpr)
	}
	for _, ch := range n.Children {
		p.walkVNode(ch)
	}
	for _, ch := range n.Else {
		p.walkVNode(ch)
	}
}

func (p *uiProjector) walkExpr(root *ir.Expr) {
	if root == nil {
		return
	}
	ir.WalkExpr(root, func(e *ir.Expr) bool {
		if e == nil {
			return false
		}
		p.walkType(e.Type)
		for _, ta := range e.TypeArgs {
			p.walkType(ta)
		}
		if e.TypeName != "" {
			p.markType(e.TypeName)
		}
		for _, in := range e.Inits {
			p.walkType(in.Type)
		}
		for _, cb := range e.Captures {
			p.walkType(cb.Type)
		}
		for _, pm := range e.Params {
			p.walkType(pm.Type)
		}
		for _, st := range e.Stmts {
			p.walkStmtMeta(st)
		}
		for _, arm := range e.Arms {
			p.walkPattern(arm.Pattern)
		}
		switch e.Kind {
		case ir.ExprCall:
			if e.Name != "" {
				p.markFunc(e.Name)
			}
		case ir.ExprCollectionOp:
			if e.Name != "" {
				p.markFunc(e.Name)
			}
		case ir.ExprPerform, ir.ExprReconcile:
			if e.Effect != "" {
				p.markEffect(e.Effect)
			}
		case ir.ExprCompensate:
			if e.Compensator != "" {
				p.markEffect(e.Compensator)
				p.markFunc(e.Compensator)
			}
		case ir.ExprSpawn:
			if e.Actor != "" {
				p.markActor(e.Actor)
			}
		}
		return true
	})
}

func (p *uiProjector) walkStmtMeta(st *ir.Stmt) {
	if st == nil {
		return
	}
	p.walkType(st.Type)
	if st.Kind == ir.StmtDeferCompensate && st.Compensator != "" {
		p.markEffect(st.Compensator)
		p.markFunc(st.Compensator)
	}
	for _, arm := range st.Arms {
		p.walkPattern(arm.Pattern)
	}
	for _, s := range st.Then {
		p.walkStmtMeta(s)
	}
	for _, s := range st.Else {
		p.walkStmtMeta(s)
	}
	for _, s := range st.Body {
		p.walkStmtMeta(s)
	}
}

func (p *uiProjector) walkPattern(pat *ir.Pattern) {
	if pat == nil {
		return
	}
	if pat.TypeName != "" {
		p.markType(pat.TypeName)
	}
	for _, sub := range pat.Sub {
		p.walkPattern(sub)
	}
	for _, f := range pat.Fields {
		p.walkPattern(f.Pattern)
	}
}

func (p *uiProjector) walkType(t *ir.Type) {
	if t == nil || p.seenTypePtr[t] {
		return
	}
	p.seenTypePtr[t] = true
	switch t.Kind {
	case ir.TypeNamed, ir.TypeRecord, ir.TypeChoice, ir.TypeArena, ir.TypeRef:
		if t.Name != "" {
			p.markType(t.Name)
		}
	case ir.TypeActorRef:
		if t.Name != "" {
			p.markActor(t.Name)
		}
	}
	if t.EffectName != "" {
		p.markEffect(t.EffectName)
	}
	for _, eff := range t.Effects {
		p.markEffect(eff)
	}
	p.walkType(t.Key)
	p.walkType(t.Elem)
	p.walkType(t.Err)
	p.walkType(t.Priority)
	p.walkType(t.Return)
	p.walkType(t.Msg)
	p.walkType(t.Reply)
	for _, e := range t.Elems {
		p.walkType(e)
	}
	for _, pm := range t.Params {
		p.walkType(pm)
	}
	for _, f := range t.Fields {
		p.walkType(f.Type)
	}
	for _, v := range t.Variants {
		for _, f := range v.Fields {
			p.walkType(f.Type)
		}
	}
	for _, cv := range t.ClosureVariants {
		for _, f := range cv.EnvFields {
			p.walkType(f.Type)
		}
	}
}

func (p *uiProjector) markType(name string) {
	if name == "" || p.types[name] {
		return
	}
	td := p.prog.LookupType(name)
	if td == nil {
		return
	}
	p.types[name] = true
	p.walkType(td.Body)
}

func (p *uiProjector) markFunc(name string) {
	if name == "" || p.funcs[name] {
		return
	}
	fn := p.prog.LookupFunc(name)
	if fn == nil {
		return
	}
	p.funcs[name] = true
	for _, pm := range fn.Params {
		p.walkType(pm.Type)
	}
	p.walkType(fn.Return)
	for _, eff := range fn.Effects {
		p.markEffect(eff)
	}
	p.walkExpr(fn.Body)
}

func (p *uiProjector) markEffect(name string) {
	if name == "" || p.effects[name] {
		return
	}
	ef := p.prog.LookupEffect(name)
	if ef == nil {
		return
	}
	p.effects[name] = true
	p.walkType(ef.RequestType)
	p.walkType(ef.ResultType)
	if ef.CompensatingEffect != "" {
		p.markEffect(ef.CompensatingEffect)
	}
}

func (p *uiProjector) markActor(name string) {
	if name == "" || p.actors[name] {
		return
	}
	act := p.prog.LookupActor(name)
	if act == nil {
		return
	}
	p.actors[name] = true
	p.walkType(act.StateType)
	p.walkType(act.MessageType)
	p.walkType(act.ReplyType)
	for _, eff := range act.Effects {
		p.markEffect(eff)
	}
	p.walkExpr(act.InitExpr)
	for _, h := range act.Handlers {
		p.walkType(h.ParamType)
		for _, eff := range h.Effects {
			p.markEffect(eff)
		}
		p.walkExpr(h.Body)
	}
}
