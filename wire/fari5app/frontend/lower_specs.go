package frontend

import "github.com/WillBeebe/fari/wire/fari5app/ir"

func (l *lowerer) lowerCheckpointDecl(ck CheckpointDecl) ir.CheckpointSchema {
	out := ir.CheckpointSchema{
		StateType:           l.lowerType(ck.StateType, nil),
		PendingTicketsBound: ck.PendingTicketsBound,
		RequireExactPins:    ck.RequireExactPins,
		AllowedMigrations:   append([]string(nil), ck.AllowedMigrations...),
		Span:                ck.Span,
	}
	if ck.EventType != nil {
		out.EventType = l.lowerType(ck.EventType, nil)
	}
	for _, ctr := range ck.Counters {
		out.Counters = append(out.Counters, ir.FieldDecl{
			Name: ctr.Name, Type: l.lowerType(ctr.Type, nil), Span: ctr.Span,
		})
	}
	return out
}

func (l *lowerer) lowerStateMachine() {
	if l.file.StateMachine == nil {
		return
	}
	sm := l.file.StateMachine
	spec := &ir.StateMachineSpec{
		InitFn:     sm.InitFn,
		StepFn:     sm.StepFn,
		Budget:     sm.Budget,
		Checkpoint: l.lowerCheckpointDecl(sm.Checkpoint),
		Span:       sm.Span,
	}
	if sm.InputType != nil {
		spec.InputType = l.lowerType(sm.InputType, nil)
	}
	if sm.StateType != nil {
		spec.StateType = l.lowerType(sm.StateType, nil)
	}
	if sm.EventType != nil {
		spec.EventType = l.lowerType(sm.EventType, nil)
	}
	if sm.ReplyType != nil {
		spec.ReplyType = l.lowerType(sm.ReplyType, nil)
	}
	explicitIDs := make(map[string]bool, len(sm.Continuations))
	for _, c := range sm.Continuations {
		explicitIDs[c.ID] = true
		cd := ir.ContinuationDecl{
			ID:            c.ID,
			Name:          c.ID,
			PendingEffect: c.PendingEffect,
			ResumeParam:   c.ResumeParam,
			Span:          c.Span,
		}
		if c.ResumeType != nil {
			cd.ResumeType = l.lowerType(c.ResumeType, nil)
		}
		for _, lf := range c.LiveCaptures {
			cd.LiveCaptures = append(cd.LiveCaptures, ir.FieldDecl{
				Name: lf.Name, Type: l.lowerType(lf.Type, nil), Span: lf.Span,
			})
		}
		if c.Body != nil {
			sc := newLowerScope("continuation:"+c.ID, nil, nil)
			for _, lf := range cd.LiveCaptures {
				sc.bind(lf.Name, lf.Type, false, lf.Span)
			}
			if cd.ResumeParam != "" {
				sc.bind(cd.ResumeParam, cd.ResumeType, false, cd.Span)
			}
			cd.Body, _ = l.lowerBlockAsExpr(sc, c.Body, nil)
		}
		spec.Continuations = append(spec.Continuations, cd)
	}
	// Attach any automatically extracted P2 await continuations from StepFn if not explicitly listed.
	for _, ac := range l.autoConts {
		if !explicitIDs[ac.ID] {
			spec.Continuations = append(spec.Continuations, ac)
		}
	}
	l.prog.StateMachine = spec
}

func (l *lowerer) lowerActorsAndSupervisors() {
	for i, a := range l.file.Actors {
		irA := &l.prog.Actors[i]
		if a.InitExpr != nil {
			sc := newLowerScope(a.Name+".init", irA.StateType, irA.Effects)
			irA.InitExpr, _ = l.lowerExpr(sc, a.InitExpr, irA.StateType)
		}
		for _, h := range a.Handlers {
			irH := ir.ActorHandler{
				Name:        h.Name,
				MessageName: h.MessageName,
				ParamName:   h.ParamName,
				Effects:     ir.NewEffectRow(h.Effects...),
				Span:        h.Span,
			}
			if h.ParamType != nil {
				irH.ParamType = l.lowerType(h.ParamType, nil)
			}
			if h.Body != nil {
				sc := newLowerScope(a.Name+"."+h.Name, irA.ReplyType, irH.Effects)
				if irA.StateType != nil && h.ParamName != "state" {
					sc.bind("state", irA.StateType, false, a.Span)
				}
				if h.ParamName != "" {
					sc.bind(h.ParamName, irH.ParamType, false, h.Span)
				}
				irH.Body, _ = l.lowerBlockAsExpr(sc, h.Body, nil)
			}
			irA.Handlers = append(irA.Handlers, irH)
		}
	}
	for _, s := range l.file.Supervisors {
		sp := ir.SupervisorSpec{
			Name:                    s.Name,
			Export:                  s.Export,
			Strategy:                s.Strategy,
			MaxRestarts:             s.MaxRestarts,
			WindowMS:                s.WindowMS,
			EpochIncrementOnRestart: s.EpochIncrementOnRestart,
			OnExhausted:             s.OnExhausted,
			Span:                    s.Span,
		}
		for _, ch := range s.Children {
			sp.Children = append(sp.Children, ir.SupervisedChildSpec{
				Name:               ch.Name,
				Actor:              ch.Actor,
				Restart:            ch.Restart,
				BudgetShare:        ch.BudgetShare,
				ShutdownDeadlineMS: ch.ShutdownDeadlineMS,
				Span:               ch.Span,
			})
		}
		l.prog.Supervisors = append(l.prog.Supervisors, sp)
	}
}

func (l *lowerer) lowerP4ToP7Specs() {
	for _, s := range l.file.Services {
		svc := ir.ServiceSpec{Name: s.Name, Version: s.Version, Limits: s.Limits, StoreRef: s.StoreRef, Span: s.Span}
		for _, r := range s.Routes {
			rt := ir.RouteSpec{
				Name: r.Name, Method: r.Method, Path: r.Path, HandlerFn: r.HandlerFn,
				AuthRequirement: r.AuthRequirement, IdempotencyKeyExpr: r.IdempotencyKeyExpr,
				Effects: ir.NewEffectRow(r.Effects...), Span: r.Span,
			}
			if r.InputType != nil {
				rt.InputType = l.lowerType(r.InputType, nil)
			}
			if r.OutputType != nil {
				rt.OutputType = l.lowerType(r.OutputType, nil)
			}
			if r.ErrorType != nil {
				rt.ErrorType = l.lowerType(r.ErrorType, nil)
			}
			svc.Routes = append(svc.Routes, rt)
		}
		l.prog.Services = append(l.prog.Services, svc)
	}

	for _, w := range l.file.Workflows {
		wf := ir.WorkflowSpec{
			Name: w.Name, Checkpoint: l.lowerCheckpointDecl(w.Checkpoint),
			CompensationOrder: w.CompensationOrder, Span: w.Span,
		}
		if w.InputType != nil {
			wf.InputType = l.lowerType(w.InputType, nil)
		}
		if w.StateType != nil {
			wf.StateType = l.lowerType(w.StateType, nil)
		}
		if w.OutputType != nil {
			wf.OutputType = l.lowerType(w.OutputType, nil)
		}
		for _, st := range w.Steps {
			wf.Steps = append(wf.Steps, ir.WorkflowStepSpec{
				Name: st.Name, Fn: st.Fn, Compensator: st.Compensator,
				Retry: st.Retry, TimeoutMS: st.TimeoutMS, Span: st.Span,
			})
		}
		l.prog.Workflows = append(l.prog.Workflows, wf)
	}

	for _, st := range l.file.Stores {
		sp := ir.StoreSpec{
			Name: st.Name, Kind: st.Kind, Version: st.Version,
			Transactions: append([]ir.TxPlanSpec(nil), st.Transactions...),
			Migrations:   append([]ir.MigrationSpec(nil), st.Migrations...),
			Span:         st.Span,
		}
		for _, e := range st.Entities {
			sp.Entities = append(sp.Entities, ir.EntitySpec{
				Name: e.Name, KeyType: l.lowerType(e.KeyType, nil), ValueType: l.lowerType(e.ValueType, nil),
				Indexes: append([]string(nil), e.Indexes...), UniqueConstraints: append([]string(nil), e.UniqueConstraints...),
				MaxRecords: e.MaxRecords, Span: e.Span,
			})
		}
		l.prog.Stores = append(l.prog.Stores, sp)
	}

	for _, pr := range l.file.Protocols {
		pSpec := ir.ProtocolSpec{
			Name: pr.Name, Roles: append([]string(nil), pr.Roles...),
			InitialState: pr.InitialState, Terminals: append([]string(nil), pr.Terminals...), Span: pr.Span,
		}
		for _, tr := range pr.Transitions {
			itr := ir.ProtocolTransition{
				From: tr.From, Sender: tr.Sender, Receiver: tr.Receiver,
				MessageName: tr.MessageName, DeadlineMS: tr.DeadlineMS, To: tr.To, Span: tr.Span,
			}
			if tr.PayloadType != nil {
				itr.PayloadType = l.lowerType(tr.PayloadType, nil)
			}
			pSpec.Transitions = append(pSpec.Transitions, itr)
		}
		l.prog.Protocols = append(l.prog.Protocols, pSpec)
	}

	for _, cl := range l.file.CLIs {
		cSpec := ir.CLISpec{Name: cl.Name, Summary: cl.Summary, Span: cl.Span}
		for _, cmd := range cl.Commands {
			ic := ir.CLICommandSpec{
				Name: cmd.Name, Description: cmd.Description, HandlerFn: cmd.HandlerFn, RouteRef: cmd.RouteRef, Span: cmd.Span,
			}
			for _, a := range cmd.Args {
				ic.Args = append(ic.Args, ir.CLIArgSpec{Name: a.Name, Type: l.lowerType(a.Type, nil), Required: a.Required, Help: a.Help, Span: a.Span})
			}
			for _, fl := range cmd.Flags {
				ic.Flags = append(ic.Flags, ir.CLIFlagSpec{Name: fl.Name, Short: fl.Short, Type: l.lowerType(fl.Type, nil), Default: fl.Default, Help: fl.Help, Span: fl.Span})
			}
			cSpec.Commands = append(cSpec.Commands, ic)
		}
		l.prog.CLIs = append(l.prog.CLIs, cSpec)
	}

	for _, cl := range l.file.Clients {
		cSpec := ir.ClientSpec{Name: cl.Name, TargetService: cl.TargetService, AuthScheme: cl.AuthScheme, Span: cl.Span}
		for _, ep := range cl.Endpoints {
			ie := ir.ClientEndpointSpec{Name: ep.Name, RouteRef: ep.RouteRef, Retry: ep.Retry, TimeoutMS: ep.TimeoutMS, Span: ep.Span}
			if ep.InputType != nil {
				ie.InputType = l.lowerType(ep.InputType, nil)
			}
			if ep.OutputType != nil {
				ie.OutputType = l.lowerType(ep.OutputType, nil)
			}
			if ep.ErrorType != nil {
				ie.ErrorType = l.lowerType(ep.ErrorType, nil)
			}
			cSpec.Endpoints = append(cSpec.Endpoints, ie)
		}
		l.prog.Clients = append(l.prog.Clients, cSpec)
	}

	for _, u := range l.file.UIs {
		ui := ir.UISpec{
			Name: u.Name, Interactive: u.Interactive, RootComponent: u.RootComponent,
			Styles:     append([]ir.StyleSheetSpec(nil), u.Styles...),
			Routes:     append([]ir.UIRouteSpec(nil), u.Routes...),
			EscapeHTML: u.EscapeHTML, KeyboardNav: u.KeyboardNav, ReducedMotion: u.ReducedMotion, Span: u.Span,
		}
		for _, st := range u.Streams {
			ist := ir.UIStreamSpec{
				Name: st.Name, Transport: st.Transport, Channel: st.Channel,
				QueueLimit: st.QueueLimit, SequenceOrdered: st.SequenceOrdered, ReconnectMS: st.ReconnectMS, Span: st.Span,
			}
			if st.EventType != nil {
				ist.EventType = l.lowerType(st.EventType, nil)
			}
			ui.Streams = append(ui.Streams, ist)
		}
		for _, c := range u.Components {
			ic := ir.UIComponentSpec{Name: c.Name, KeyedPatching: c.KeyedPatching, Span: c.Span}
			if c.StateType != nil {
				ic.StateType = l.lowerType(c.StateType, nil)
			}
			if c.EventType != nil {
				ic.EventType = l.lowerType(c.EventType, nil)
			}
			for _, pr := range c.Props {
				ic.Props = append(ic.Props, ir.FieldDecl{Name: pr.Name, Type: l.lowerType(pr.Type, nil), Span: pr.Span})
			}
			if c.InitExpr != nil {
				sc := newLowerScope(u.Name+"."+c.Name+".init", ic.StateType, nil)
				ic.InitExpr, _ = l.lowerExpr(sc, c.InitExpr, ic.StateType)
			}
			for _, d := range c.Derived {
				rt := l.lowerType(d.ResultType, nil)
				sc := newLowerScope(u.Name+"."+c.Name+".derived."+d.Name, rt, nil)
				if ic.StateType != nil {
					sc.bind("state", ic.StateType, false, c.Span)
				}
				de, _ := l.lowerExpr(sc, d.Expr, rt)
				ic.Derived = append(ic.Derived, ir.DerivedStateSpec{Name: d.Name, ResultType: rt, Expr: de, Span: d.Span})
			}
			for _, h := range c.Handlers {
				ih := ir.UIEventHandler{EventName: h.EventName, ParamName: h.ParamName, Effects: ir.NewEffectRow(h.Effects...), Span: h.Span}
				if h.ParamType != nil {
					ih.ParamType = l.lowerType(h.ParamType, nil)
				}
				if h.Body != nil {
					sc := newLowerScope(u.Name+"."+c.Name+"."+h.EventName, ic.StateType, ih.Effects)
					if ic.StateType != nil && h.ParamName != "state" {
						sc.bind("state", ic.StateType, false, c.Span)
					}
					if h.ParamName != "" {
						sc.bind(h.ParamName, ih.ParamType, false, h.Span)
					}
					ih.Body, _ = l.lowerBlockAsExpr(sc, h.Body, nil)
				}
				ic.Handlers = append(ic.Handlers, ih)
			}
			ic.View = l.lowerVNode(c.View, ic.StateType)
			ui.Components = append(ui.Components, ic)
		}
		l.prog.UIs = append(l.prog.UIs, ui)
	}

	for _, g := range l.file.Generators {
		ig := ir.GeneratorSpec{
			Name: g.Name, Kind: g.Kind, MinInt: g.MinInt, MaxInt: g.MaxInt,
			MinLen: g.MinLen, MaxLen: g.MaxLen, ElemGen: g.ElemGen, SubGens: append([]string(nil), g.SubGens...),
			CustomFn: g.CustomFn, Span: g.Span,
		}
		if g.OutputType != nil {
			ig.OutputType = l.lowerType(g.OutputType, nil)
		}
		l.prog.Generators = append(l.prog.Generators, ig)
	}

	for _, pr := range l.file.Properties {
		ip := ir.PropertySpec{
			Name: pr.Name, MaxCases: pr.MaxCases, ShrinkMaxSteps: pr.ShrinkMaxSteps,
			VirtualClock: pr.VirtualClock, Differential: pr.Differential, Span: pr.Span,
		}
		sc := newLowerScope("property:"+pr.Name, ir.TBool(), nil)
		for _, q := range pr.Quantifiers {
			qt := l.lowerType(q.Type, nil)
			ip.Quantifiers = append(ip.Quantifiers, ir.GeneratorBinding{Name: q.Name, Generator: q.Generator, Type: qt, Span: q.Span})
			sc.bind(q.Name, qt, false, q.Span)
		}
		if pr.Precondition != nil {
			ip.Precondition, _ = l.lowerExpr(sc, pr.Precondition, ir.TBool())
		}
		if pr.Invariant != nil {
			ip.Invariant, _ = l.lowerExpr(sc, pr.Invariant, ir.TBool())
		}
		l.prog.Properties = append(l.prog.Properties, ip)
	}

	for _, sc := range l.file.Scenarios {
		isc := ir.ScenarioSpec{
			Name: sc.Name, EntryFn: sc.EntryFn, Seed: sc.Seed, VirtualClockInit: sc.VirtualClockInit,
			Faults: append([]ir.FaultInjectionSpec(nil), sc.Faults...), Differential: sc.Differential, Span: sc.Span,
		}
		lsc := newLowerScope("scenario:"+sc.Name, ir.TBool(), nil)
		for _, ev := range sc.Events {
			var pl *ir.Expr
			if ev.Payload != nil {
				pl, _ = l.lowerExpr(lsc, ev.Payload, nil)
			}
			isc.Events = append(isc.Events, ir.ScenarioEventSpec{AtMS: ev.AtMS, Kind: ev.Kind, Payload: pl, Span: ev.Span})
		}
		for _, as := range sc.Assertions {
			var ae *ir.Expr
			if as.Expr != nil {
				ae, _ = l.lowerExpr(lsc, as.Expr, ir.TBool())
			}
			isc.Assertions = append(isc.Assertions, ir.ScenarioAssertion{Name: as.Name, Expr: ae, Message: as.Message, Span: as.Span})
		}
		l.prog.Scenarios = append(l.prog.Scenarios, isc)
	}
}

func (l *lowerer) lowerVNode(vn *VNodeDecl, stateT *ir.Type) *ir.VNodeSpec {
	if vn == nil {
		return nil
	}
	if l.vnodeDepth >= maxLowerDepth {
		l.addErr(ir.ErrLimit, vn.Span, "UI VNode nesting depth exceeds limit %d", maxLowerDepth)
		return nil
	}
	l.vnodeDepth++
	defer func() { l.vnodeDepth-- }()
	sc := newLowerScope("ui:view", nil, nil)
	if stateT != nil {
		sc.bind("state", stateT, false, vn.Span)
	}
	out := &ir.VNodeSpec{
		Kind: vn.Kind, Tag: vn.Tag, Text: vn.Text, ItemVar: vn.ItemVar, Component: vn.Component,
		AriaAttrs: vn.AriaAttrs, Classes: append([]string(nil), vn.Classes...),
		StyleRefs: append([]string(nil), vn.StyleRefs...), Events: vn.Events, Span: vn.Span,
	}
	if vn.Expr != nil {
		out.Expr, _ = l.lowerExpr(sc, vn.Expr, nil)
	}
	if vn.Cond != nil {
		out.Cond, _ = l.lowerExpr(sc, vn.Cond, ir.TBool())
	}
	if vn.VirtualList != nil {
		vl := vn.VirtualList
		out.VirtualList = &ir.VirtualListSpec{
			ItemVar: vl.ItemVar, ItemHeightPX: vl.ItemHeightPX, ViewportItems: vl.ViewportItems,
			Overscan: vl.Overscan, MaxItems: vl.MaxItems, Template: l.lowerVNode(vl.Template, stateT), Span: vl.Span,
		}
	}
	if vn.Table != nil {
		tb := vn.Table
		itb := &ir.TableSpec{Caption: tb.Caption, MaxRows: tb.MaxRows, Span: tb.Span}
		for _, col := range tb.Columns {
			itb.Columns = append(itb.Columns, ir.TableColumnSpec{Key: col.Key, Header: col.Header, Scope: col.Scope, SortKey: col.SortKey, Span: col.Span})
		}
		out.Table = itb
	}
	if vn.Dialog != nil {
		dg := vn.Dialog
		idg := &ir.DialogSpec{Title: dg.Title, OnCloseEvent: dg.OnCloseEvent, Modal: dg.Modal, FocusTrap: dg.FocusTrap, Span: dg.Span}
		if dg.OpenExpr != nil {
			idg.OpenExpr, _ = l.lowerExpr(sc, dg.OpenExpr, ir.TBool())
		}
		for _, ch := range dg.Children {
			idg.Children = append(idg.Children, l.lowerVNode(ch, stateT))
		}
		out.Dialog = idg
	}
	if vn.Form != nil {
		fm := vn.Form
		ifm := &ir.FormSpec{OnSubmitEvent: fm.OnSubmitEvent, SubmitLabel: fm.SubmitLabel, Span: fm.Span}
		for _, fl := range fm.Fields {
			ifm.Fields = append(ifm.Fields, ir.FormFieldSpec{
				Name: fl.Name, Label: fl.Label, InputType: fl.InputType,
				ValueType: l.lowerType(fl.ValueType, nil), ValidatorFn: fl.ValidatorFn, Required: fl.Required, Span: fl.Span,
			})
		}
		out.Form = ifm
	}
	if vn.SVG != nil {
		sg := vn.SVG
		out.SVG = &ir.SVGSpec{Width: sg.Width, Height: sg.Height, ViewBox: sg.ViewBox, MaxElements: sg.MaxElements, Span: sg.Span}
	}
	if vn.Canvas != nil {
		cv := vn.Canvas
		out.Canvas = &ir.CanvasSpec{Width: cv.Width, Height: cv.Height, MaxOps: cv.MaxOps, Span: cv.Span}
	}
	for _, ch := range vn.Children {
		out.Children = append(out.Children, l.lowerVNode(ch, stateT))
	}
	for _, ch := range vn.Else {
		out.Else = append(out.Else, l.lowerVNode(ch, stateT))
	}
	return out
}
