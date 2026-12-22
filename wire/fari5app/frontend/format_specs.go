package frontend

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (fm *formatter) writeEffectDecl(ef EffectDecl) {
	fm.line("effect %s", ef.Name)
	fm.indent++
	if ef.Kind != "" {
		fm.line("kind %s", ef.Kind)
	}
	if ef.RequestType != nil {
		fm.line("request %s", formatTypeExpr(ef.RequestType))
	}
	if ef.ResultType != nil {
		fm.line("result %s", formatTypeExpr(ef.ResultType))
	}
	if ef.RequiredCapability != "" {
		fm.line("capability %s", strconv.Quote(ef.RequiredCapability))
	}
	if ef.MaxCalls > 0 {
		fm.line("max_calls %d", ef.MaxCalls)
	}
	if ef.MaxRequestBytes > 0 {
		fm.line("max_request_bytes %d", ef.MaxRequestBytes)
	}
	if ef.MaxResultBytes > 0 {
		fm.line("max_result_bytes %d", ef.MaxResultBytes)
	}
	if ef.DeadlineMS > 0 {
		fm.line("deadline %d ms", ef.DeadlineMS)
	}
	if ef.Delivery != "" {
		fm.line("delivery %s", ef.Delivery)
	}
	if ef.Idempotent {
		fm.line("idempotent true")
	}
	if ef.CompensatingEffect != "" {
		fm.line("compensator %s", ef.CompensatingEffect)
	}
	if ef.Retry.MaxAttempts > 0 {
		fm.line("retry %s", formatRetryInline(ef.Retry))
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeCheckpointClause(ck CheckpointDecl) {
	var parts []string
	if ck.StateType != nil {
		parts = append(parts, "state "+formatTypeExpr(ck.StateType))
	}
	if ck.EventType != nil {
		parts = append(parts, "event "+formatTypeExpr(ck.EventType))
	}
	if ck.PendingTicketsBound > 0 {
		parts = append(parts, fmt.Sprintf("pending_tickets %d", ck.PendingTicketsBound))
	}
	parts = append(parts, fmt.Sprintf("require_exact_pins %v", ck.RequireExactPins))
	if len(ck.Counters) == 0 && len(ck.AllowedMigrations) == 0 {
		fm.line("checkpoint %s", strings.Join(parts, " "))
		return
	}
	fm.line("checkpoint %s do", strings.Join(parts, " "))
	fm.indent++
	for _, ctr := range ck.Counters {
		fm.line("counter %s: %s", ctr.Name, formatTypeExpr(ctr.Type))
	}
	for _, am := range ck.AllowedMigrations {
		fm.line("allow_migration %s", strconv.Quote(am))
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeStateMachine(sm StateMachineDecl) {
	fm.line("state_machine")
	fm.indent++
	if sm.InitFn != "" {
		fm.line("init %s", sm.InitFn)
	}
	if sm.StepFn != "" {
		fm.line("step %s", sm.StepFn)
	}
	if sm.InputType != nil {
		fm.line("input %s", formatTypeExpr(sm.InputType))
	}
	if sm.StateType != nil {
		fm.line("state %s", formatTypeExpr(sm.StateType))
	}
	if sm.EventType != nil {
		fm.line("event %s", formatTypeExpr(sm.EventType))
	}
	if sm.ReplyType != nil {
		fm.line("reply %s", formatTypeExpr(sm.ReplyType))
	}
	if b := formatBudgetInline(sm.Budget); b != "" {
		fm.line("budget %s", b)
	}
	if sm.Checkpoint.StateType != nil || sm.Checkpoint.PendingTicketsBound > 0 {
		fm.writeCheckpointClause(sm.Checkpoint)
	}
	for _, c := range sm.Continuations {
		head := fmt.Sprintf("continuation %s", c.ID)
		if c.PendingEffect != "" {
			head += " on " + c.PendingEffect
		}
		if c.ResumeParam != "" {
			head += fmt.Sprintf("(%s: %s)", c.ResumeParam, formatTypeExpr(c.ResumeType))
		}
		fm.line("%s", head)
		fm.indent++
		for _, capF := range c.LiveCaptures {
			fm.line("capture %s: %s", capF.Name, formatTypeExpr(capF.Type))
		}
		if c.Body != nil {
			fm.line("body")
			fm.indent++
			fm.writeBlock(c.Body)
			fm.indent--
		}
		fm.indent--
		fm.line("end")
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeActorDecl(a ActorDecl) {
	pfx := ""
	if a.Export {
		pfx = "export "
	}
	fm.line("%sactor %s", pfx, a.Name)
	fm.indent++
	if a.StateType != nil {
		fm.line("state %s", formatTypeExpr(a.StateType))
	}
	if a.InitExpr != nil {
		fm.pad()
		fm.b.WriteString("init ")
		fm.writeExprInline(a.InitExpr)
		fm.b.WriteByte('\n')
	}
	if a.MessageType != nil {
		fm.line("message %s", formatTypeExpr(a.MessageType))
	}
	if a.ReplyType != nil {
		fm.line("reply %s", formatTypeExpr(a.ReplyType))
	}
	if a.MailboxLimit > 0 {
		fm.line("mailbox_limit %d", a.MailboxLimit)
	}
	if a.Backpressure != "" {
		fm.line("backpressure %s", a.Backpressure)
	}
	fm.line("per_sender_order %v", a.PerSenderOrder)
	if a.RestartEpochPin {
		fm.line("restart_epoch_pin true")
	}
	if len(a.Effects) > 0 {
		fm.line("requires {%s}", strings.Join(a.Effects, ", "))
	}
	if b := formatBudgetInline(a.Budget); b != "" {
		fm.line("budget %s", b)
	}
	for _, h := range a.Handlers {
		head := "on " + h.Name
		if h.ParamName != "" {
			head += fmt.Sprintf("(%s: %s)", h.ParamName, formatTypeExpr(h.ParamType))
		}
		if len(h.Effects) > 0 {
			head += fmt.Sprintf(" requires {%s}", strings.Join(h.Effects, ", "))
		}
		fm.line("%s", head)
		fm.indent++
		fm.writeBlock(h.Body)
		fm.indent--
		fm.line("end")
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeSupervisorDecl(s SupervisorDecl) {
	pfx := ""
	if s.Export {
		pfx = "export "
	}
	fm.line("%ssupervisor %s", pfx, s.Name)
	fm.indent++
	fm.line("strategy %s", s.Strategy)
	fm.line("max_restarts %d", s.MaxRestarts)
	fm.line("window %d ms", s.WindowMS)
	fm.line("epoch_increment %v", s.EpochIncrementOnRestart)
	if s.OnExhausted != "" {
		fm.line("on_exhausted %s", s.OnExhausted)
	}
	for _, ch := range s.Children {
		line := fmt.Sprintf("child %s actor %s restart %s shutdown %d ms", ch.Name, ch.Actor, ch.Restart, ch.ShutdownDeadlineMS)
		if b := formatBudgetInline(ch.BudgetShare); b != "" {
			line += " budget " + b
		}
		fm.line("%s", line)
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeServiceDecl(s ServiceDecl) {
	fm.line("service %s", s.Name)
	fm.indent++
	if s.Version != "" {
		fm.line("version %s", strconv.Quote(s.Version))
	}
	if s.StoreRef != "" {
		fm.line("store %s", s.StoreRef)
	}
	if b := formatBudgetInline(s.Limits); b != "" {
		fm.line("limits %s", b)
	}
	for _, r := range s.Routes {
		var parts []string
		parts = append(parts, fmt.Sprintf("route %s %s %s", r.Name, r.Method, strconv.Quote(r.Path)))
		if r.InputType != nil {
			parts = append(parts, "input "+formatTypeExpr(r.InputType))
		}
		if r.OutputType != nil {
			parts = append(parts, "output "+formatTypeExpr(r.OutputType))
		}
		if r.ErrorType != nil {
			parts = append(parts, "error "+formatTypeExpr(r.ErrorType))
		}
		if r.HandlerFn != "" {
			parts = append(parts, "handler "+r.HandlerFn)
		}
		if r.AuthRequirement != "" {
			parts = append(parts, "auth "+strconv.Quote(r.AuthRequirement))
		}
		if r.IdempotencyKeyExpr != "" {
			parts = append(parts, "idempotency_key "+strconv.Quote(r.IdempotencyKeyExpr))
		}
		if len(r.Effects) > 0 {
			parts = append(parts, "requires {"+strings.Join(r.Effects, ", ")+"}")
		}
		fm.line("%s", strings.Join(parts, " "))
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeWorkflowDecl(w WorkflowDecl) {
	fm.line("workflow %s", w.Name)
	fm.indent++
	if w.InputType != nil {
		fm.line("input %s", formatTypeExpr(w.InputType))
	}
	if w.StateType != nil {
		fm.line("state %s", formatTypeExpr(w.StateType))
	}
	if w.OutputType != nil {
		fm.line("output %s", formatTypeExpr(w.OutputType))
	}
	if w.Checkpoint.StateType != nil || w.Checkpoint.PendingTicketsBound > 0 {
		fm.writeCheckpointClause(w.Checkpoint)
	}
	if w.CompensationOrder != "" {
		fm.line("compensation_order %s", w.CompensationOrder)
	}
	for _, st := range w.Steps {
		var parts []string
		parts = append(parts, "step "+st.Name)
		if st.Fn != "" {
			parts = append(parts, "fn "+st.Fn)
		}
		if st.Compensator != "" {
			parts = append(parts, "compensator "+st.Compensator)
		}
		if st.Retry.MaxAttempts > 0 {
			parts = append(parts, "retry "+formatRetryInline(st.Retry))
		}
		if st.TimeoutMS > 0 {
			parts = append(parts, fmt.Sprintf("timeout %d ms", st.TimeoutMS))
		}
		fm.line("%s", strings.Join(parts, " "))
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeStoreDecl(st StoreDecl) {
	fm.line("store %s", st.Name)
	fm.indent++
	fm.line("kind %s", st.Kind)
	if st.Version != "" {
		fm.line("version %s", strconv.Quote(st.Version))
	}
	for _, e := range st.Entities {
		line := fmt.Sprintf("entity %s key %s value %s max_records %d", e.Name, formatTypeExpr(e.KeyType), formatTypeExpr(e.ValueType), e.MaxRecords)
		for _, idx := range e.Indexes {
			line += " index " + idx
		}
		for _, u := range e.UniqueConstraints {
			line += " unique " + u
		}
		fm.line("%s", line)
	}
	for _, tx := range st.Transactions {
		var parts []string
		parts = append(parts, "transaction "+tx.Name)
		if len(tx.Reads) > 0 {
			parts = append(parts, "reads "+strings.Join(tx.Reads, ", "))
		}
		if len(tx.Writes) > 0 {
			parts = append(parts, "writes "+strings.Join(tx.Writes, ", "))
		}
		if tx.ConflictKey != "" {
			parts = append(parts, "conflict_key "+strconv.Quote(tx.ConflictKey))
		}
		parts = append(parts, fmt.Sprintf("max_ops %d", tx.MaxOps))
		fm.line("%s", strings.Join(parts, " "))
	}
	for _, m := range st.Migrations {
		line := fmt.Sprintf("migration %s from %s to %s host_approval %v reversible %v",
			m.ID, strconv.Quote(m.FromVersion), strconv.Quote(m.ToVersion), m.RequiresHostApproval, m.Reversible)
		for _, step := range m.Steps {
			line += " step " + strconv.Quote(step)
		}
		fm.line("%s", line)
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeProtocolDecl(pr ProtocolDecl) {
	fm.line("protocol %s", pr.Name)
	fm.indent++
	if len(pr.Roles) > 0 {
		fm.line("roles %s", strings.Join(pr.Roles, ", "))
	}
	if pr.InitialState != "" {
		fm.line("initial %s", pr.InitialState)
	}
	if len(pr.Terminals) > 0 {
		fm.line("terminals %s", strings.Join(pr.Terminals, ", "))
	}
	for _, tr := range pr.Transitions {
		line := fmt.Sprintf("transition %s -> %s %s to %s %s", tr.From, tr.To, tr.Sender, tr.Receiver, tr.MessageName)
		if tr.PayloadType != nil {
			line += ": " + formatTypeExpr(tr.PayloadType)
		}
		if tr.DeadlineMS > 0 {
			line += fmt.Sprintf(" deadline %d ms", tr.DeadlineMS)
		}
		fm.line("%s", line)
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeCLIDecl(cl CLIDecl) {
	fm.line("cli %s", cl.Name)
	fm.indent++
	if cl.Summary != "" {
		fm.line("summary %s", strconv.Quote(cl.Summary))
	}
	for _, cmd := range cl.Commands {
		var parts []string
		parts = append(parts, "command "+cmd.Name)
		if cmd.Description != "" {
			parts = append(parts, "description "+strconv.Quote(cmd.Description))
		}
		if cmd.HandlerFn != "" {
			parts = append(parts, "handler "+cmd.HandlerFn)
		}
		if cmd.RouteRef != "" {
			parts = append(parts, "route "+cmd.RouteRef)
		}
		for _, a := range cmd.Args {
			s := fmt.Sprintf("arg %s: %s", a.Name, formatTypeExpr(a.Type))
			if a.Required {
				s += " required"
			}
			parts = append(parts, s)
		}
		for _, fl := range cmd.Flags {
			s := fmt.Sprintf("flag %s: %s", fl.Name, formatTypeExpr(fl.Type))
			if fl.Short != "" {
				s += " short " + strconv.Quote(fl.Short)
			}
			if fl.Default != "" {
				s += " default " + strconv.Quote(fl.Default)
			}
			parts = append(parts, s)
		}
		fm.line("%s", strings.Join(parts, " "))
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeClientDecl(cl ClientDecl) {
	fm.line("client %s", cl.Name)
	fm.indent++
	if cl.TargetService != "" {
		fm.line("service %s", cl.TargetService)
	}
	if cl.AuthScheme != "" {
		fm.line("auth %s", strconv.Quote(cl.AuthScheme))
	}
	for _, ep := range cl.Endpoints {
		var parts []string
		parts = append(parts, "endpoint "+ep.Name)
		if ep.RouteRef != "" {
			parts = append(parts, "route "+ep.RouteRef)
		}
		if ep.InputType != nil {
			parts = append(parts, "input "+formatTypeExpr(ep.InputType))
		}
		if ep.OutputType != nil {
			parts = append(parts, "output "+formatTypeExpr(ep.OutputType))
		}
		if ep.ErrorType != nil {
			parts = append(parts, "error "+formatTypeExpr(ep.ErrorType))
		}
		if ep.Retry.MaxAttempts > 0 {
			parts = append(parts, "retry "+formatRetryInline(ep.Retry))
		}
		if ep.TimeoutMS > 0 {
			parts = append(parts, fmt.Sprintf("timeout %d ms", ep.TimeoutMS))
		}
		fm.line("%s", strings.Join(parts, " "))
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeUIDecl(u UIDecl) {
	fm.line("ui %s", u.Name)
	fm.indent++
	fm.line("interactive %v", u.Interactive)
	if u.RootComponent != "" {
		fm.line("root %s", u.RootComponent)
	}
	fm.line("escape_html %v", u.EscapeHTML)
	fm.line("keyboard_nav %v", u.KeyboardNav)
	fm.line("reduced_motion %v", u.ReducedMotion)
	for _, r := range u.Routes {
		line := fmt.Sprintf("route %s component %s", strconv.Quote(r.Path), r.Component)
		if r.Title != "" {
			line += " title " + strconv.Quote(r.Title)
		}
		fm.line("%s", line)
	}
	for _, st := range u.Streams {
		line := fmt.Sprintf("stream %s %s %s", st.Name, st.Transport, strconv.Quote(st.Channel))
		if st.EventType != nil {
			line += " event " + formatTypeExpr(st.EventType)
		}
		if st.QueueLimit > 0 {
			line += fmt.Sprintf(" queue_limit %d", st.QueueLimit)
		}
		line += fmt.Sprintf(" ordered %v", st.SequenceOrdered)
		if st.ReconnectMS > 0 {
			line += fmt.Sprintf(" reconnect %d ms", st.ReconnectMS)
		}
		fm.line("%s", line)
	}
	for _, ss := range u.Styles {
		fm.line("style %s scope %s reduced_motion %v", ss.Name, strconv.Quote(ss.Scope), ss.ReducedMotionSupport)
		fm.indent++
		for _, k := range sortedMapKeys(ss.Tokens) {
			fm.line("token %s %s", strconv.Quote(k), strconv.Quote(ss.Tokens[k]))
		}
		for _, r := range ss.Rules {
			var props []string
			for _, pk := range sortedMapKeys(r.Properties) {
				props = append(props, fmt.Sprintf("%s: %s", strconv.Quote(pk), strconv.Quote(r.Properties[pk])))
			}
			media := ""
			if r.MediaQuery != "" {
				media = " media " + strconv.Quote(r.MediaQuery)
			}
			fm.line("rule %s%s { %s }", strconv.Quote(r.Selector), media, strings.Join(props, ", "))
		}
		fm.indent--
		fm.line("end")
	}
	for _, c := range u.Components {
		fm.line("component %s", c.Name)
		fm.indent++
		if c.StateType != nil {
			fm.line("state %s", formatTypeExpr(c.StateType))
		}
		if c.InitExpr != nil {
			fm.pad()
			fm.b.WriteString("init ")
			fm.writeExprInline(c.InitExpr)
			fm.b.WriteByte('\n')
		}
		if c.EventType != nil {
			fm.line("event %s", formatTypeExpr(c.EventType))
		}
		fm.line("keyed_patching %v", c.KeyedPatching)
		for _, pr := range c.Props {
			fm.line("prop %s: %s", pr.Name, formatTypeExpr(pr.Type))
		}
		for _, d := range c.Derived {
			fm.pad()
			fmt.Fprintf(fm.b, "derived %s: %s = ", d.Name, formatTypeExpr(d.ResultType))
			fm.writeExprInline(d.Expr)
			fm.b.WriteByte('\n')
		}
		for _, h := range c.Handlers {
			head := "on " + h.EventName
			if h.ParamName != "" {
				head += fmt.Sprintf("(%s: %s)", h.ParamName, formatTypeExpr(h.ParamType))
			}
			if len(h.Effects) > 0 {
				head += fmt.Sprintf(" requires {%s}", strings.Join(h.Effects, ", "))
			}
			fm.line("%s", head)
			fm.indent++
			fm.writeBlock(h.Body)
			fm.indent--
			fm.line("end")
		}
		if c.View != nil {
			fm.line("view")
			fm.indent++
			fm.writeVNode(c.View)
			fm.indent--
		}
		fm.indent--
		fm.line("end")
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeVNode(vn *VNodeDecl) {
	if vn == nil || fm.depth >= maxFormatDepth {
		return
	}
	fm.depth++
	defer func() { fm.depth-- }()
	switch vn.Kind {
	case ir.VNodeText:
		fm.line("text %s", strconv.Quote(vn.Text))
	case ir.VNodeBoundText:
		fm.pad()
		fm.b.WriteString("bound_text ")
		fm.writeExprInline(vn.Expr)
		fm.b.WriteByte('\n')
	case ir.VNodeElement:
		line := fmt.Sprintf("element %s", strconv.Quote(vn.Tag))
		for _, cl := range vn.Classes {
			line += " class " + strconv.Quote(cl)
		}
		for _, ek := range sortedMapKeys(vn.Events) {
			line += fmt.Sprintf(" on %s -> %s", ek, vn.Events[ek])
		}
		for _, ak := range sortedMapKeys(vn.AriaAttrs) {
			line += fmt.Sprintf(" aria %s %s", strconv.Quote(ak), strconv.Quote(vn.AriaAttrs[ak]))
		}
		if len(vn.Children) == 0 {
			fm.line("%s", line)
		} else {
			fm.line("%s do", line)
			fm.indent++
			for _, ch := range vn.Children {
				fm.writeVNode(ch)
			}
			fm.indent--
			fm.line("end")
		}
	case ir.VNodeIf:
		fm.pad()
		fm.b.WriteString("if ")
		fm.writeExprInline(vn.Cond)
		fm.b.WriteString(" then\n")
		fm.indent++
		for _, ch := range vn.Children {
			fm.writeVNode(ch)
		}
		fm.indent--
		if len(vn.Else) > 0 {
			fm.line("else")
			fm.indent++
			for _, ch := range vn.Else {
				fm.writeVNode(ch)
			}
			fm.indent--
		}
		fm.line("end")
	case ir.VNodeVirtualList:
		vl := vn.VirtualList
		fm.line("virtual_list item %s item_height %d viewport %d overscan %d max_items %d",
			vl.ItemVar, vl.ItemHeightPX, vl.ViewportItems, vl.Overscan, vl.MaxItems)
		fm.indent++
		fm.writeVNode(vl.Template)
		fm.indent--
		fm.line("end")
	case ir.VNodeTable:
		tb := vn.Table
		fm.line("table caption %s max_rows %d", strconv.Quote(tb.Caption), tb.MaxRows)
		fm.indent++
		for _, col := range tb.Columns {
			fm.line("column %s %s", col.Key, strconv.Quote(col.Header))
		}
		fm.indent--
		fm.line("end")
	case ir.VNodeDialog:
		dg := vn.Dialog
		fm.pad()
		fmt.Fprintf(fm.b, "dialog title %s", strconv.Quote(dg.Title))
		if dg.OpenExpr != nil {
			fm.b.WriteString(" open ")
			fm.writeExprInline(dg.OpenExpr)
		}
		if dg.OnCloseEvent != "" {
			fmt.Fprintf(fm.b, " on_close %s", dg.OnCloseEvent)
		}
		fm.b.WriteByte('\n')
		fm.indent++
		for _, ch := range dg.Children {
			fm.writeVNode(ch)
		}
		fm.indent--
		fm.line("end")
	case ir.VNodeForm:
		fSpec := vn.Form
		head := "form"
		if fSpec.OnSubmitEvent != "" {
			head += " on_submit " + fSpec.OnSubmitEvent
		}
		fm.line("%s", head)
		fm.indent++
		for _, fl := range fSpec.Fields {
			req := ""
			if fl.Required {
				req = " required"
			}
			fm.line("field %s: %s%s", fl.Name, formatTypeExpr(fl.ValueType), req)
		}
		fm.indent--
		fm.line("end")
	case ir.VNodeSVG:
		sg := vn.SVG
		line := fmt.Sprintf("svg width %d height %d max_elements %d", sg.Width, sg.Height, sg.MaxElements)
		if sg.ViewBox != "" {
			line += " view_box " + strconv.Quote(sg.ViewBox)
		}
		fm.line("%s", line)
	case ir.VNodeCanvas:
		cv := vn.Canvas
		fm.line("canvas width %d height %d max_ops %d", cv.Width, cv.Height, cv.MaxOps)
	case ir.VNodeComponent:
		fm.line("component %s", vn.Component)
	}
}

func (fm *formatter) writeGeneratorDecl(g GeneratorDecl) {
	fm.line("generator %s", g.Name)
	fm.indent++
	fm.line("kind %s", g.Kind)
	if g.OutputType != nil {
		fm.line("output %s", formatTypeExpr(g.OutputType))
	}
	if g.MinInt != 0 || g.MaxInt != 0 {
		fm.line("min_int %d", g.MinInt)
		fm.line("max_int %d", g.MaxInt)
	}
	if g.MinLen != 0 || g.MaxLen != 0 {
		fm.line("min_len %d", g.MinLen)
		fm.line("max_len %d", g.MaxLen)
	}
	if g.ElemGen != "" {
		fm.line("elem_gen %s", g.ElemGen)
	}
	if g.CustomFn != "" {
		fm.line("custom_fn %s", g.CustomFn)
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writePropertyDecl(pr PropertyDecl) {
	fm.line("property %s", pr.Name)
	fm.indent++
	for _, q := range pr.Quantifiers {
		line := fmt.Sprintf("forall %s: %s", q.Name, formatTypeExpr(q.Type))
		if q.Generator != "" {
			line += " from " + q.Generator
		}
		fm.line("%s", line)
	}
	if pr.Precondition != nil {
		fm.pad()
		fm.b.WriteString("precondition ")
		fm.writeExprInline(pr.Precondition)
		fm.b.WriteByte('\n')
	}
	if pr.Invariant != nil {
		fm.pad()
		fm.b.WriteString("invariant ")
		fm.writeExprInline(pr.Invariant)
		fm.b.WriteByte('\n')
	}
	fm.line("max_cases %d", pr.MaxCases)
	fm.line("shrink_max_steps %d", pr.ShrinkMaxSteps)
	if pr.VirtualClock {
		fm.line("virtual_clock true")
	}
	if pr.Differential {
		fm.line("differential true")
	}
	fm.indent--
	fm.line("end")
}

func (fm *formatter) writeScenarioDecl(sc ScenarioDecl) {
	fm.line("scenario %s", sc.Name)
	fm.indent++
	if sc.EntryFn != "" {
		fm.line("entry %s", sc.EntryFn)
	}
	fm.line("seed %d", sc.Seed)
	if sc.VirtualClockInit != 0 {
		fm.line("virtual_clock_init %d", sc.VirtualClockInit)
	}
	for _, ev := range sc.Events {
		fm.pad()
		fmt.Fprintf(fm.b, "event at %d ms %s", ev.AtMS, ev.Kind)
		if ev.Payload != nil {
			fm.b.WriteByte(' ')
			fm.writeExprInline(ev.Payload)
		}
		fm.b.WriteByte('\n')
	}
	for _, fl := range sc.Faults {
		line := fmt.Sprintf("fault at %d %s", fl.AtStep, fl.Kind)
		if fl.TargetTicket != "" {
			line += " ticket " + strconv.Quote(fl.TargetTicket)
		}
		if fl.DelayMS > 0 {
			line += fmt.Sprintf(" delay %d ms", fl.DelayMS)
		}
		fm.line("%s", line)
	}
	for _, as := range sc.Assertions {
		fm.pad()
		fmt.Fprintf(fm.b, "assert %s ", as.Name)
		fm.writeExprInline(as.Expr)
		if as.Message != "" {
			fmt.Fprintf(fm.b, " %s", strconv.Quote(as.Message))
		}
		fm.b.WriteByte('\n')
	}
	if sc.Differential {
		fm.line("differential true")
	}
	fm.indent--
	fm.line("end")
}
