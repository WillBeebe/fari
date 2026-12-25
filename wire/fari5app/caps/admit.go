package caps

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// AdmissionReport records the span-accurate target admission result for a Program.
type AdmissionReport struct {
	Target       TargetKind   `json:"target"`
	Admitted     bool         `json:"admitted"`
	CheckedTypes int          `json:"checked_types"`
	CheckedExprs int          `json:"checked_exprs"`
	FeaturesUsed []FeatureKey `json:"features_used,omitempty"`
	Diagnostics  ir.DiagList  `json:"diagnostics,omitempty"`
}

// Admit verifies prog independently and checks every type, operation, effect,
// identifier, and P2-P7 declaration against the Registry target spec, failing
// closed at the exact offending source span.
func Admit(prog *ir.Program, target TargetKind) (*AdmissionReport, ir.DiagList) {
	return Default().Admit(prog, target)
}

// AdmitWithVerify verifies prog independently, checks prog against Default()'s
// authoritative TargetSpec for target, and returns the reusable *ir.VerifyResult.
func AdmitWithVerify(prog *ir.Program, target TargetKind) (*AdmissionReport, *ir.VerifyResult, ir.DiagList) {
	return Default().AdmitWithVerify(prog, target)
}

// AdmitPreverified checks prog against Default()'s authoritative TargetSpec for target,
// reusing vr when non-nil instead of re-running ir.Verify(prog).
func AdmitPreverified(prog *ir.Program, target TargetKind, vr *ir.VerifyResult) (*AdmissionReport, ir.DiagList) {
	return Default().AdmitPreverified(prog, target, vr)
}

// Admit checks prog against r's authoritative TargetSpec for target.
func (r *Registry) Admit(prog *ir.Program, target TargetKind) (*AdmissionReport, ir.DiagList) {
	rep, _, diags := r.AdmitWithVerify(prog, target)
	return rep, diags
}

// AdmitWithVerify verifies prog once, checks prog against r's authoritative TargetSpec
// for target, and returns the reusable *ir.VerifyResult.
func (r *Registry) AdmitWithVerify(prog *ir.Program, target TargetKind) (*AdmissionReport, *ir.VerifyResult, ir.DiagList) {
	return r.admitWithVerifyResult(prog, target, nil)
}

// AdmitPreverified checks prog against r's authoritative TargetSpec for target,
// reusing vr when non-nil instead of re-running ir.Verify(prog). If vr is nil,
// it falls back to ir.Verify(prog); if vr is invalid, admission fails closed.
func (r *Registry) AdmitPreverified(prog *ir.Program, target TargetKind, vr *ir.VerifyResult) (*AdmissionReport, ir.DiagList) {
	rep, _, diags := r.admitWithVerifyResult(prog, target, vr)
	return rep, diags
}

func (r *Registry) admitWithVerifyResult(prog *ir.Program, target TargetKind, preverified *ir.VerifyResult) (*AdmissionReport, *ir.VerifyResult, ir.DiagList) {
	rep := &AdmissionReport{Target: target}
	if r == nil {
		d := ir.NewDiag(ir.ErrTarget, ir.Span{}, "capability registry is nil").WithTarget(string(target))
		rep.Diagnostics = ir.DiagList{d}
		return rep, nil, rep.Diagnostics
	}
	spec, ok := r.Lookup(target)
	if !ok || !spec.Supported {
		d := ir.NewDiag(ir.ErrTarget, ir.Span{}, "unsupported compilation target %q", target).WithTarget(string(target))
		rep.Diagnostics = ir.DiagList{d}
		return rep, nil, rep.Diagnostics
	}
	if prog == nil {
		d := ir.NewDiag(ir.ErrTarget, ir.Span{}, "target %q requires a non-nil Program", target).WithTarget(string(target))
		rep.Diagnostics = ir.DiagList{d}
		return rep, nil, rep.Diagnostics
	}

	var diags ir.DiagList
	vr := preverified
	if vr == nil {
		// First verify IR independently; invalid IR never bypasses target admission.
		var irDiags ir.DiagList
		vr, irDiags = ir.Verify(prog)
		if irDiags.HasErrors() {
			diags.Add(irDiags...)
		}
	} else if vr.Diagnostics.HasErrors() {
		diags.Add(vr.Diagnostics...)
	} else if !vr.Valid {
		diags.Add(ir.NewDiag(ir.ErrTarget, ir.Span{}, "preverified IR is invalid for target %q", target).WithTarget(string(target)))
	}

	ctx := &admitCtx{
		prog:     prog,
		spec:     spec,
		rep:      rep,
		usedFeat: make(map[FeatureKey]bool),
		diags:    &diags,
	}
	ctx.checkProgram()

	feats := make([]FeatureKey, 0, len(ctx.usedFeat))
	for fk := range ctx.usedFeat {
		feats = append(feats, fk)
	}
	sort.Slice(feats, func(i, j int) bool { return feats[i] < feats[j] })
	rep.FeaturesUsed = feats
	rep.Diagnostics = diags.Sort()
	rep.Admitted = !rep.Diagnostics.HasErrors()
	return rep, vr, rep.Diagnostics
}

type admitCtx struct {
	prog     *ir.Program
	spec     TargetSpec
	rep      *AdmissionReport
	usedFeat map[FeatureKey]bool
	diags    *ir.DiagList
}

func (c *admitCtx) reject(sp ir.Span, format string, args ...any) {
	c.diags.Add(ir.NewDiag(ir.ErrTarget, sp, format, args...).WithTarget(string(c.spec.Target)))
}

func (c *admitCtx) requireFeature(feat FeatureKey, sp ir.Span, what string) bool {
	c.usedFeat[feat] = true
	if !c.spec.AllowsFeature(feat) {
		c.reject(sp, "target %s does not support %s (missing capability %q)", c.spec.Target, what, feat)
		return false
	}
	return true
}

func (c *admitCtx) checkIdent(name string, sp ir.Span, role string) {
	if c.spec.IsReservedIdentifier(name) {
		c.reject(sp, "%s identifier %q collides with reserved word on target %s", role, name, c.spec.Target)
	}
}

func (c *admitCtx) checkProgram() {
	c.usedFeat[FeatPureCompute] = true
	for _, td := range c.prog.Types {
		c.checkIdent(td.Name, td.Span, "type")
		c.checkType(td.Body, td.Span, td.Name, map[string]bool{})
	}
	for _, ef := range c.prog.Effects {
		c.requireFeature(FeatEffectsAwait, ef.Span, fmt.Sprintf("effect declaration %q", ef.Name))
		c.checkEffectKind(ef.Kind, ef.Span, ef.Name)
		c.checkType(ef.RequestType, ef.Span, ef.Name+".request", map[string]bool{})
		c.checkType(ef.ResultType, ef.Span, ef.Name+".result", map[string]bool{})
	}
	for _, fn := range c.prog.Functions {
		c.checkIdent(fn.Name, fn.Span, "function")
		for _, p := range fn.Params {
			c.checkIdent(p.Name, p.Span, "parameter")
			c.checkType(p.Type, p.Span, fn.Name+"."+p.Name, map[string]bool{})
		}
		c.checkType(fn.Return, fn.Span, fn.Name+".return", map[string]bool{})
		for _, eff := range fn.Effects {
			c.checkEffectName(eff, fn.Span, "function "+fn.Name)
		}
		if fn.Body != nil {
			ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
	}
	if sm := c.prog.StateMachine; sm != nil {
		c.requireFeature(FeatCheckpoints, sm.Span, "state machine / checkpoint specification")
		c.checkType(sm.InputType, sm.Span, "state_machine.input", map[string]bool{})
		c.checkType(sm.StateType, sm.Span, "state_machine.state", map[string]bool{})
		c.checkType(sm.EventType, sm.Span, "state_machine.event", map[string]bool{})
		c.checkType(sm.ReplyType, sm.Span, "state_machine.reply", map[string]bool{})
		c.checkType(sm.Checkpoint.StateType, sm.Checkpoint.Span, "checkpoint.state", map[string]bool{})
		c.checkType(sm.Checkpoint.EventType, sm.Checkpoint.Span, "checkpoint.event", map[string]bool{})
		for _, ctr := range sm.Checkpoint.Counters {
			c.checkType(ctr.Type, ctr.Span, "checkpoint.counter."+ctr.Name, map[string]bool{})
		}
		for _, cont := range sm.Continuations {
			c.requireFeature(FeatEffectsAwait, cont.Span, fmt.Sprintf("continuation %q", cont.ID))
			c.checkType(cont.ResumeType, cont.Span, cont.ID+".resume", map[string]bool{})
			for _, lf := range cont.LiveCaptures {
				c.checkType(lf.Type, lf.Span, cont.ID+".capture."+lf.Name, map[string]bool{})
			}
			if cont.Body != nil {
				ir.WalkExpr(cont.Body, func(e *ir.Expr) bool {
					c.checkExpr(e)
					return true
				})
			}
		}
	}
	for _, a := range c.prog.Actors {
		c.requireFeature(FeatActors, a.Span, fmt.Sprintf("actor %q", a.Name))
		c.checkIdent(a.Name, a.Span, "actor")
		c.checkType(a.StateType, a.Span, a.Name+".state", map[string]bool{})
		c.checkType(a.MessageType, a.Span, a.Name+".message", map[string]bool{})
		c.checkType(a.ReplyType, a.Span, a.Name+".reply", map[string]bool{})
		for _, eff := range a.Effects {
			c.checkEffectName(eff, a.Span, "actor "+a.Name)
		}
		if a.InitExpr != nil {
			ir.WalkExpr(a.InitExpr, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
		for _, h := range a.Handlers {
			c.checkType(h.ParamType, h.Span, a.Name+"."+h.Name+".param", map[string]bool{})
			for _, eff := range h.Effects {
				c.checkEffectName(eff, h.Span, "actor "+a.Name+"."+h.Name)
			}
			ir.WalkExpr(h.Body, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
	}
	for _, sp := range c.prog.Supervisors {
		c.requireFeature(FeatSupervision, sp.Span, fmt.Sprintf("supervisor %q", sp.Name))
	}
	for _, svc := range c.prog.Services {
		c.requireFeature(FeatService, svc.Span, fmt.Sprintf("service %q", svc.Name))
		for _, r := range svc.Routes {
			c.checkType(r.InputType, r.Span, r.Name+".input", map[string]bool{})
			c.checkType(r.OutputType, r.Span, r.Name+".output", map[string]bool{})
			c.checkType(r.ErrorType, r.Span, r.Name+".error", map[string]bool{})
			for _, eff := range r.Effects {
				c.checkEffectName(eff, r.Span, "route "+r.Name)
			}
		}
	}
	for _, wf := range c.prog.Workflows {
		c.requireFeature(FeatWorkflow, wf.Span, fmt.Sprintf("workflow %q", wf.Name))
		c.checkType(wf.InputType, wf.Span, wf.Name+".input", map[string]bool{})
		c.checkType(wf.StateType, wf.Span, wf.Name+".state", map[string]bool{})
		c.checkType(wf.OutputType, wf.Span, wf.Name+".output", map[string]bool{})
		c.checkType(wf.Checkpoint.StateType, wf.Checkpoint.Span, wf.Name+".checkpoint", map[string]bool{})
	}
	for _, st := range c.prog.Stores {
		c.requireFeature(FeatStore, st.Span, fmt.Sprintf("store %q", st.Name))
		for _, ent := range st.Entities {
			c.checkType(ent.KeyType, ent.Span, st.Name+"."+ent.Name+".key", map[string]bool{})
			c.checkType(ent.ValueType, ent.Span, st.Name+"."+ent.Name+".value", map[string]bool{})
		}
	}
	for _, pr := range c.prog.Protocols {
		c.requireFeature(FeatProtocol, pr.Span, fmt.Sprintf("protocol %q", pr.Name))
		for _, tr := range pr.Transitions {
			c.checkType(tr.PayloadType, tr.Span, pr.Name+"."+tr.MessageName, map[string]bool{})
		}
	}
	for _, cli := range c.prog.CLIs {
		c.requireFeature(FeatCLI, cli.Span, fmt.Sprintf("CLI %q", cli.Name))
		for _, cmd := range cli.Commands {
			for _, arg := range cmd.Args {
				c.checkType(arg.Type, arg.Span, cli.Name+"."+cmd.Name+"."+arg.Name, map[string]bool{})
			}
			for _, fl := range cmd.Flags {
				c.checkType(fl.Type, fl.Span, cli.Name+"."+cmd.Name+"."+fl.Name, map[string]bool{})
			}
		}
	}
	for _, cl := range c.prog.Clients {
		c.requireFeature(FeatClient, cl.Span, fmt.Sprintf("client %q", cl.Name))
		for _, ep := range cl.Endpoints {
			c.checkType(ep.InputType, ep.Span, cl.Name+"."+ep.Name+".input", map[string]bool{})
			c.checkType(ep.OutputType, ep.Span, cl.Name+"."+ep.Name+".output", map[string]bool{})
			c.checkType(ep.ErrorType, ep.Span, cl.Name+"."+ep.Name+".error", map[string]bool{})
		}
	}
	for _, ui := range c.prog.UIs {
		if ui.Interactive {
			c.requireFeature(FeatUIInteractive, ui.Span, fmt.Sprintf("interactive UI %q", ui.Name))
		} else {
			c.requireFeature(FeatUIStaticSSR, ui.Span, fmt.Sprintf("static SSR UI %q", ui.Name))
		}
		for _, st := range ui.Streams {
			c.requireFeature(FeatUIStreams, st.Span, fmt.Sprintf("UI stream %q", st.Name))
			c.checkType(st.EventType, st.Span, ui.Name+".stream."+st.Name, map[string]bool{})
		}
		for _, css := range ui.Styles {
			c.requireFeature(FeatUICSS, css.Span, fmt.Sprintf("stylesheet %q", css.Name))
		}
		for _, comp := range ui.Components {
			c.checkType(comp.StateType, comp.Span, comp.Name+".state", map[string]bool{})
			c.checkType(comp.EventType, comp.Span, comp.Name+".event", map[string]bool{})
			for _, prop := range comp.Props {
				c.checkType(prop.Type, prop.Span, comp.Name+".prop."+prop.Name, map[string]bool{})
			}
			if comp.InitExpr != nil {
				ir.WalkExpr(comp.InitExpr, func(e *ir.Expr) bool {
					c.checkExpr(e)
					return true
				})
			}
			for _, d := range comp.Derived {
				c.checkType(d.ResultType, d.Span, comp.Name+".derived."+d.Name, map[string]bool{})
				ir.WalkExpr(d.Expr, func(e *ir.Expr) bool {
					c.checkExpr(e)
					return true
				})
			}
			for _, h := range comp.Handlers {
				c.checkType(h.ParamType, h.Span, comp.Name+"."+h.EventName+".param", map[string]bool{})
				for _, eff := range h.Effects {
					c.checkEffectName(eff, h.Span, "UI handler "+comp.Name+"."+h.EventName)
				}
				ir.WalkExpr(h.Body, func(e *ir.Expr) bool {
					c.checkExpr(e)
					return true
				})
			}
			c.checkVNode(comp.View)
		}
	}
	for _, sc := range c.prog.Scenarios {
		c.requireFeature(FeatScenarios, sc.Span, fmt.Sprintf("scenario %q", sc.Name))
		for _, ev := range sc.Events {
			ir.WalkExpr(ev.Payload, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
		for _, as := range sc.Assertions {
			ir.WalkExpr(as.Expr, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
	}
	for _, prop := range c.prog.Properties {
		c.requireFeature(FeatScenarios, prop.Span, fmt.Sprintf("property %q", prop.Name))
		for _, q := range prop.Quantifiers {
			c.checkType(q.Type, q.Span, prop.Name+"."+q.Name, map[string]bool{})
		}
		ir.WalkExpr(prop.Precondition, func(e *ir.Expr) bool {
			c.checkExpr(e)
			return true
		})
		ir.WalkExpr(prop.Invariant, func(e *ir.Expr) bool {
			c.checkExpr(e)
			return true
		})
	}
	for _, gen := range c.prog.Generators {
		c.requireFeature(FeatScenarios, gen.Span, fmt.Sprintf("generator %q", gen.Name))
		c.checkType(gen.OutputType, gen.Span, gen.Name+".output", map[string]bool{})
	}
	if c.prog.UsesMillion8() && !c.usedFeat[FeatMillion8] {
		c.requireFeature(FeatMillion8, ir.Span{}, "Million8 decoding/types")
	}
}

func (c *admitCtx) checkEffectKind(ek ir.EffectKind, sp ir.Span, owner string) {
	if ek == "" {
		ek = ir.EffExternal
	}
	if !c.spec.AllowsEffectKind(ek) {
		c.reject(sp, "effect kind %q in %s is forbidden on target %s", ek, owner, c.spec.Target)
	}
}

func (c *admitCtx) checkEffectName(name string, sp ir.Span, owner string) {
	if ef := c.prog.LookupEffect(name); ef != nil {
		c.requireFeature(FeatEffectsAwait, sp, fmt.Sprintf("effect %q in %s", name, owner))
		c.checkEffectKind(ef.Kind, sp, owner)
		return
	}
	ek := ir.EffectKind(name)
	if !c.spec.AllowsEffectKind(ek) {
		c.reject(sp, "effect %q in %s is forbidden on target %s", name, owner, c.spec.Target)
	}
}

func (c *admitCtx) checkType(t *ir.Type, sp ir.Span, owner string, seen map[string]bool) {
	if t == nil {
		return
	}
	if !t.Span.IsZero() {
		sp = t.Span
	}
	c.rep.CheckedTypes++
	if ir.IsMillion8TypeKind(t.Kind) {
		c.usedFeat[FeatMillion8] = true
		if !c.spec.AllowsType(t.Kind) || !c.spec.AllowsFeature(FeatMillion8) {
			c.reject(sp, "target %s does not support Million8 decoding/types (type %s in %s)", c.spec.Target, t.Kind, owner)
			return
		}
	}
	if !c.spec.AllowsType(t.Kind) {
		c.reject(sp, "type %s in %s is unsupported on target %s", t.Kind, owner, c.spec.Target)
		return
	}
	switch t.Kind {
	case ir.TypeFixed:
		c.requireFeature(FeatFixedPoint, sp, "Fixed<Scale> arithmetic")
	case ir.TypeFloat64:
		c.requireFeature(FeatFloat64Profile, sp, "Float64 profile")
	case ir.TypeTimestamp, ir.TypeDuration:
		c.requireFeature(FeatTimeDuration, sp, string(t.Kind))
	case ir.TypeSeq, ir.TypeMap, ir.TypeSet, ir.TypeQueue:
		c.requireFeature(FeatCollections, sp, string(t.Kind))
	case ir.TypePQueue:
		c.requireFeature(FeatPQueue, sp, "PQueue")
	case ir.TypeArena, ir.TypeRef:
		c.requireFeature(FeatArenaRef, sp, string(t.Kind))
	case ir.TypeJsonValue, ir.TypeJsonPresence:
		c.requireFeature(FeatJsonCodec, sp, string(t.Kind))
	case ir.TypeClosure:
		c.requireFeature(FeatClosures, sp, "defunctionalized closure")
	case ir.TypeHostHandle:
		c.requireFeature(FeatHostHandles, sp, "HostHandle")
	}

	c.checkType(t.Key, sp, owner+".key", seen)
	c.checkType(t.Elem, sp, owner+".elem", seen)
	c.checkType(t.Err, sp, owner+".err", seen)
	c.checkType(t.Priority, sp, owner+".priority", seen)
	c.checkType(t.Return, sp, owner+".return", seen)
	c.checkType(t.Msg, sp, owner+".msg", seen)
	c.checkType(t.Reply, sp, owner+".reply", seen)
	for _, e := range t.Elems {
		c.checkType(e, sp, owner, seen)
	}
	for _, p := range t.Params {
		c.checkType(p, sp, owner, seen)
	}
	for _, f := range t.Fields {
		c.checkIdent(f.Name, f.Span, "field")
		c.checkType(f.Type, f.Span, owner+"."+f.Name, seen)
	}
	for _, v := range t.Variants {
		c.checkIdent(v.Name, v.Span, "variant")
		for _, f := range v.Fields {
			c.checkIdent(f.Name, f.Span, "variant_field")
			c.checkType(f.Type, f.Span, owner+"."+v.Name+"."+f.Name, seen)
		}
	}
	if t.Kind == ir.TypeClosure {
		for _, eff := range t.Effects {
			c.checkEffectName(eff, sp, owner+".closure")
		}
		for _, cv := range t.ClosureVariants {
			for _, f := range cv.EnvFields {
				c.checkType(f.Type, f.Span, owner+".closure."+cv.Tag+"."+f.Name, seen)
			}
		}
	}
	if t.Kind == ir.TypeNamed && !seen[t.Name] {
		if td := c.prog.LookupType(t.Name); td != nil && td.Body != nil {
			seen[t.Name] = true
			c.checkType(td.Body, sp, t.Name, seen)
		}
	}
}

func (c *admitCtx) checkPattern(p *ir.Pattern, fallback ir.Span) {
	if p == nil {
		return
	}
	sp := p.Span
	if sp.IsZero() {
		sp = fallback
	}
	switch p.Kind {
	case ir.PatWildcard, ir.PatVar, ir.PatRange, ir.PatTuple, ir.PatRecord, ir.PatChoice,
		ir.PatSome, ir.PatNone, ir.PatOk, ir.PatErr:
	case ir.PatConst:
		if p.Const != nil && p.Const.ConstKind == ir.ConstMillion8 {
			c.usedFeat[FeatMillion8] = true
			if !c.spec.AllowsType(ir.TypeMillion8) || !c.spec.AllowsFeature(FeatMillion8) {
				c.reject(sp, "target %s does not support Million8 decoding/types (Million8 literal pattern)", c.spec.Target)
			}
		}
	case ir.PatJsonPresence:
		c.requireFeature(FeatJsonCodec, sp, "json_presence pattern")
	default:
		c.reject(sp, "pattern kind %q is unsupported on target %s", p.Kind, c.spec.Target)
	}
	for _, s := range p.Sub {
		c.checkPattern(s, sp)
	}
	for _, f := range p.Fields {
		c.checkPattern(f.Pattern, sp)
	}
}

func (c *admitCtx) checkStmtMeta(st *ir.Stmt) {
	if st == nil {
		return
	}
	c.checkType(st.Type, st.Span, "stmt."+string(st.Kind), map[string]bool{})
	switch st.Kind {
	case ir.StmtLet, ir.StmtAssign, ir.StmtExpr, ir.StmtReturn, ir.StmtIf, ir.StmtBreak, ir.StmtContinue:
	case ir.StmtMatch:
		for _, arm := range st.Arms {
			armSp := arm.Span
			if armSp.IsZero() {
				armSp = st.Span
			}
			c.checkPattern(arm.Pattern, armSp)
		}
	case ir.StmtRepeat:
		c.requireFeature(FeatBoundedLoops, st.Span, "repeat statement")
	case ir.StmtDeferCompensate:
		c.requireFeature(FeatCompensation, st.Span, "defer_compensate")
	default:
		c.reject(st.Span, "statement kind %q is unsupported on target %s", st.Kind, c.spec.Target)
	}
	for _, s := range st.Then {
		c.checkStmtMeta(s)
	}
	for _, s := range st.Else {
		c.checkStmtMeta(s)
	}
	for _, s := range st.Body {
		c.checkStmtMeta(s)
	}
}

func (c *admitCtx) checkExpr(e *ir.Expr) {
	if e == nil {
		return
	}
	c.rep.CheckedExprs++
	c.checkType(e.Type, e.Span, "expr", map[string]bool{})
	for _, ta := range e.TypeArgs {
		c.checkType(ta, e.Span, "expr.type_arg", map[string]bool{})
	}
	for _, in := range e.Inits {
		c.checkType(in.Type, in.Span, "expr.init."+in.Name, map[string]bool{})
	}
	for _, cb := range e.Captures {
		c.checkType(cb.Type, cb.Span, "expr.capture."+cb.Name, map[string]bool{})
	}
	for _, p := range e.Params {
		c.checkType(p.Type, p.Span, "expr.param."+p.Name, map[string]bool{})
	}
	for _, st := range e.Stmts {
		c.checkStmtMeta(st)
	}
	switch e.Kind {
	case ir.ExprConst:
		switch e.ConstKind {
		case ir.ConstUnit, ir.ConstBool, ir.ConstInt, ir.ConstUInt, ir.ConstString, ir.ConstBytes:
		case ir.ConstFloat64:
			if !c.spec.AllowsType(ir.TypeFloat64) {
				c.reject(e.Span, "type Float64 in constant is unsupported on target %s", c.spec.Target)
			}
			c.requireFeature(FeatFloat64Profile, e.Span, "Float64 constant")
		case ir.ConstFixed:
			if !c.spec.AllowsType(ir.TypeFixed) {
				c.reject(e.Span, "type Fixed in constant is unsupported on target %s", c.spec.Target)
			}
			c.requireFeature(FeatFixedPoint, e.Span, "Fixed constant")
		case ir.ConstTimestamp:
			if !c.spec.AllowsType(ir.TypeTimestamp) {
				c.reject(e.Span, "type Timestamp in constant is unsupported on target %s", c.spec.Target)
			}
			c.requireFeature(FeatTimeDuration, e.Span, string(e.ConstKind)+" constant")
		case ir.ConstDuration:
			if !c.spec.AllowsType(ir.TypeDuration) {
				c.reject(e.Span, "type Duration in constant is unsupported on target %s", c.spec.Target)
			}
			c.requireFeature(FeatTimeDuration, e.Span, string(e.ConstKind)+" constant")
		case ir.ConstMillion8:
			c.usedFeat[FeatMillion8] = true
			if !c.spec.AllowsType(ir.TypeMillion8) || !c.spec.AllowsFeature(FeatMillion8) {
				c.reject(e.Span, "target %s does not support Million8 decoding/types (Million8 constant)", c.spec.Target)
			}
		default:
			c.reject(e.Span, "constant kind %q is unsupported on target %s", e.ConstKind, c.spec.Target)
		}
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy, ir.ExprDrop, ir.ExprLet, ir.ExprBlock, ir.ExprIf,
		ir.ExprReturn, ir.ExprTuple, ir.ExprTupleIndex, ir.ExprRecord, ir.ExprRecordUpdate, ir.ExprField,
		ir.ExprChoice, ir.ExprOptionSome, ir.ExprOptionNone, ir.ExprOptionIsSome, ir.ExprOptionUnwrapOr,
		ir.ExprResultOk, ir.ExprResultErr, ir.ExprPropagate, ir.ExprCast, ir.ExprFoldContinue, ir.ExprFoldBreak,
		ir.ExprBreak, ir.ExprContinue, ir.ExprSeqLit, ir.ExprCall:
	case ir.ExprMatch:
		for _, arm := range e.Arms {
			armSp := arm.Span
			if armSp.IsZero() {
				armSp = e.Span
			}
			c.checkPattern(arm.Pattern, armSp)
		}
	case ir.ExprUnary:
		switch e.UnaryOp {
		case ir.OpNeg, ir.OpNot, ir.OpBitNot, ir.OpAbs:
		case ir.OpFloatIsNaN, ir.OpFloatIsInf:
			c.requireFeature(FeatFloat64Profile, e.Span, string(e.UnaryOp))
		default:
			c.reject(e.Span, "unary op %q is unsupported on target %s", e.UnaryOp, c.spec.Target)
		}
	case ir.ExprBinary:
		switch e.BinOp {
		case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod,
			ir.OpEq, ir.OpNe, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe,
			ir.OpAnd, ir.OpOr, ir.OpBitAnd, ir.OpBitOr, ir.OpBitXor, ir.OpShl, ir.OpShr:
		default:
			c.reject(e.Span, "binary op %q is unsupported on target %s", e.BinOp, c.spec.Target)
		}
	case ir.ExprFold, ir.ExprRepeat:
		c.requireFeature(FeatBoundedLoops, e.Span, string(e.Kind))
	case ir.ExprCollectionOp:
		if !c.spec.AllowsCollOp(e.CollOp) {
			c.reject(e.Span, "collection op %s is unsupported on target %s", e.CollOp, c.spec.Target)
		}
		switch e.CollOp {
		case ir.CollPQueueNew, ir.CollPQueuePush, ir.CollPQueuePop, ir.CollPQueuePeek, ir.CollPQueueLen:
			c.requireFeature(FeatPQueue, e.Span, string(e.CollOp))
		case ir.CollArenaNew, ir.CollArenaAlloc, ir.CollArenaGet, ir.CollArenaSet, ir.CollArenaLen:
			c.requireFeature(FeatArenaRef, e.Span, string(e.CollOp))
		default:
			c.requireFeature(FeatCollections, e.Span, string(e.CollOp))
		}
	case ir.ExprStringOp:
		switch e.StringOp {
		case ir.StrByteLen, ir.StrScalarLen, ir.StrByteAt, ir.StrScalarAt,
			ir.StrByteSlice, ir.StrScalarSlice, ir.StrSplit, ir.StrJoin,
			ir.StrContains, ir.StrStartsWith, ir.StrEndsWith, ir.StrTrim,
			ir.StrToBytes, ir.StrFromBytes, ir.StrConcat, ir.StrEq:
		default:
			c.reject(e.Span, "string op %q is unsupported on target %s", e.StringOp, c.spec.Target)
		}
	case ir.ExprBytesOp:
		switch e.BytesOp {
		case ir.BytesLen, ir.BytesAt, ir.BytesSlice, ir.BytesConcat,
			ir.BytesEq, ir.BytesHexEncode, ir.BytesHexDecode:
		default:
			c.reject(e.Span, "bytes op %q is unsupported on target %s", e.BytesOp, c.spec.Target)
		}
	case ir.ExprRegexOp:
		switch e.RegexOp {
		case ir.RegexMatch, ir.RegexFind, ir.RegexCapture, ir.RegexReplace:
		default:
			c.reject(e.Span, "regex op %q is unsupported on target %s", e.RegexOp, c.spec.Target)
		}
		c.requireFeature(FeatRegex, e.Span, string(e.RegexOp))
	case ir.ExprJsonLit:
		switch e.JsonKind {
		case ir.JsonMissing, ir.JsonNull, ir.JsonBool, ir.JsonNumber, ir.JsonString, ir.JsonArray, ir.JsonObject:
		default:
			c.reject(e.Span, "JSON literal kind %q is unsupported on target %s", e.JsonKind, c.spec.Target)
		}
		c.requireFeature(FeatJsonCodec, e.Span, "JSON codec/literal")
	case ir.ExprJsonOp:
		switch e.JsonOp {
		case ir.JsonEncode, ir.JsonDecode, ir.JsonPresenceOf, ir.JsonGetField:
		default:
			c.reject(e.Span, "JSON op %q is unsupported on target %s", e.JsonOp, c.spec.Target)
		}
		c.requireFeature(FeatJsonCodec, e.Span, "JSON codec/literal")
	case ir.ExprTimeOp:
		switch e.TimeOp {
		case ir.TimeAdd, ir.TimeSub, ir.TimeDiff, ir.TimeCompare,
			ir.TimeUnixMillis, ir.TimeFromUnixMS,
			ir.DurationAdd, ir.DurationSub, ir.DurationMul, ir.DurationDiv,
			ir.DurationToUnit, ir.DurationFromUnit:
		default:
			c.reject(e.Span, "time op %q is unsupported on target %s", e.TimeOp, c.spec.Target)
		}
		c.requireFeature(FeatTimeDuration, e.Span, string(e.TimeOp))
	case ir.ExprMakeClosure, ir.ExprCallClosure:
		c.requireFeature(FeatClosures, e.Span, string(e.Kind))
	case ir.ExprPerform, ir.ExprReconcile:
		c.requireFeature(FeatEffectsAwait, e.Span, fmt.Sprintf("effect %q", e.Effect))
	case ir.ExprCheckpoint, ir.ExprRestore:
		c.requireFeature(FeatCheckpoints, e.Span, string(e.Kind))
	case ir.ExprSpawn, ir.ExprSend:
		c.requireFeature(FeatActors, e.Span, string(e.Kind))
	case ir.ExprAsk, ir.ExprSelect, ir.ExprRace, ir.ExprJoin, ir.ExprQuorum, ir.ExprDeadline, ir.ExprRetry, ir.ExprCancel:
		c.requireFeature(FeatOrchestration, e.Span, string(e.Kind))
	case ir.ExprCompensate:
		c.requireFeature(FeatCompensation, e.Span, "compensate")
	case ir.ExprMillion8Op:
		switch e.Million8Op {
		case ir.M8MillionID, ir.M8IDValue, ir.M8Word8, ir.M8Lane, ir.M8LaneAt,
			ir.M8Pack8, ir.M8Unpack8, ir.M8Parse8, ir.M8Spell8,
			ir.M8BandBin, ir.M8BinValue, ir.M8Feature, ir.M8LevelValue,
			ir.M8Tile, ir.M8AsRaw, ir.M8AsSchema:
			c.requireFeature(FeatMillion8, e.Span, "Million8 decoding/types ("+string(e.Million8Op)+")")
		default:
			c.reject(e.Span, "million8 op %q is unsupported on target %s", e.Million8Op, c.spec.Target)
		}
	default:
		c.reject(e.Span, "expression kind %q is unsupported on target %s", e.Kind, c.spec.Target)
	}
}

func (c *admitCtx) checkVNode(n *ir.VNodeSpec) {
	if n == nil {
		return
	}
	if !c.spec.AllowsVNode(n.Kind) {
		c.reject(n.Span, "UI node kind %q is unsupported on target %s", n.Kind, c.spec.Target)
	}
	if n.Kind == ir.VNodeSVG || n.Kind == ir.VNodeCanvas {
		c.requireFeature(FeatUICanvasSVG, n.Span, string(n.Kind))
	}
	for _, expr := range []*ir.Expr{n.Expr, n.Cond, n.KeyExpr, n.ItemsExpr} {
		if expr != nil {
			ir.WalkExpr(expr, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
	}
	for _, ae := range n.Attrs {
		ir.WalkExpr(ae, func(e *ir.Expr) bool {
			c.checkExpr(e)
			return true
		})
	}
	if n.Table != nil {
		for _, expr := range []*ir.Expr{n.Table.RowKeyExpr, n.Table.RowsExpr} {
			ir.WalkExpr(expr, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
		for _, col := range n.Table.Columns {
			ir.WalkExpr(col.Cell, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
	}
	if n.Dialog != nil && n.Dialog.OpenExpr != nil {
		ir.WalkExpr(n.Dialog.OpenExpr, func(e *ir.Expr) bool {
			c.checkExpr(e)
			return true
		})
	}
	if n.Form != nil {
		for _, f := range n.Form.Fields {
			c.checkType(f.ValueType, f.Span, "form.field."+f.Name, map[string]bool{})
		}
	}
	if n.VirtualList != nil {
		for _, expr := range []*ir.Expr{n.VirtualList.ItemsExpr, n.VirtualList.KeyExpr} {
			ir.WalkExpr(expr, func(e *ir.Expr) bool {
				c.checkExpr(e)
				return true
			})
		}
	}
	if n.Canvas != nil && n.Canvas.DrawExpr != nil {
		ir.WalkExpr(n.Canvas.DrawExpr, func(e *ir.Expr) bool {
			c.checkExpr(e)
			return true
		})
	}
	for _, ch := range n.Children {
		c.checkVNode(ch)
	}
	for _, ch := range n.Else {
		c.checkVNode(ch)
	}
	if n.Dialog != nil {
		for _, ch := range n.Dialog.Children {
			c.checkVNode(ch)
		}
	}
	if n.SVG != nil {
		for _, ch := range n.SVG.Elements {
			c.checkVNode(ch)
		}
	}
	if n.VirtualList != nil && n.VirtualList.Template != nil {
		c.checkVNode(n.VirtualList.Template)
	}
}
