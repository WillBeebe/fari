package ir

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/million8cat"
)

// EMillion8 constructs a compile-time Million8<Raw> word literal from 8 lane IDs.
func EMillion8(ids [8]uint32, span Span) *Expr {
	cp := make([]uint32, million8cat.Lanes)
	copy(cp, ids[:])
	return &Expr{
		Kind:        ExprConst,
		ConstKind:   ConstMillion8,
		Million8IDs: cp,
		Type:        TMillion8(million8cat.SchemaRaw),
		Span:        span,
	}
}

// IsMillion8TypeKind reports whether k is one of the native Million8 types.
func IsMillion8TypeKind(k TypeKind) bool {
	switch k {
	case TypeMillionID, TypeMillion8, TypeBandBin, TypeLevelCode:
		return true
	default:
		return false
	}
}

// ContainsMillion8Type reports whether t (or any transitively nested type,
// including behind named or opaque type declarations) contains MillionID,
// Million8<S>, BandBin, or LevelCode. Used to forbid JSON encode/decode on
// Million8 values.
func ContainsMillion8Type(prog *Program, t *Type) (bool, string) {
	return containsMillion8TypeDepth(prog, t, map[string]bool{}, nil, 0)
}

func containsMillion8TypeDepth(prog *Program, t *Type, seen map[string]bool, seenPtrs map[*Type]bool, depth int) (bool, string) {
	if t == nil || depth > maxTypeDepth {
		return false, ""
	}
	if seenPtrs != nil && seenPtrs[t] {
		return false, ""
	}
	if IsMillion8TypeKind(t.Kind) {
		return true, fmt.Sprintf("Million8 type %s is not permitted in JSON encode/decode; use pack8/unpack8 or spell8/parse8", t.String())
	}
	if seenPtrs == nil {
		seenPtrs = make(map[*Type]bool)
	}
	seenPtrs[t] = true
	defer delete(seenPtrs, t)

	switch t.Kind {
	case TypeNamed:
		for _, a := range t.Elems {
			if ok, reason := containsMillion8TypeDepth(prog, a, seen, seenPtrs, depth+1); ok {
				return true, reason
			}
		}
		if t.Name == "" || seen[t.Name] {
			return false, ""
		}
		if prog != nil {
			if td := prog.LookupType(t.Name); td != nil && td.Body != nil {
				seen[t.Name] = true
				defer delete(seen, t.Name)
				if ok, reason := containsMillion8TypeDepth(prog, td.Body, seen, seenPtrs, depth+1); ok {
					return true, fmt.Sprintf("type %s: %s", t.Name, reason)
				}
			}
		}
		return false, ""
	case TypeTuple:
		for _, e := range t.Elems {
			if ok, reason := containsMillion8TypeDepth(prog, e, seen, seenPtrs, depth+1); ok {
				return true, reason
			}
		}
	case TypeRecord:
		for _, f := range t.Fields {
			if ok, reason := containsMillion8TypeDepth(prog, f.Type, seen, seenPtrs, depth+1); ok {
				return true, fmt.Sprintf("field %s: %s", f.Name, reason)
			}
		}
	case TypeChoice:
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				if ok, reason := containsMillion8TypeDepth(prog, f.Type, seen, seenPtrs, depth+1); ok {
					return true, fmt.Sprintf("variant %s.%s: %s", v.Name, f.Name, reason)
				}
			}
		}
	case TypeOption, TypeJsonPresence, TypeSeq, TypeSet, TypeQueue, TypeArena, TypeRef, TypeTicket, TypeContinuation, TypeChannel:
		return containsMillion8TypeDepth(prog, t.Elem, seen, seenPtrs, depth+1)
	case TypePQueue:
		if ok, reason := containsMillion8TypeDepth(prog, t.Elem, seen, seenPtrs, depth+1); ok {
			return true, reason
		}
		return containsMillion8TypeDepth(prog, t.Priority, seen, seenPtrs, depth+1)
	case TypeMap:
		if ok, reason := containsMillion8TypeDepth(prog, t.Key, seen, seenPtrs, depth+1); ok {
			return true, reason
		}
		return containsMillion8TypeDepth(prog, t.Elem, seen, seenPtrs, depth+1)
	case TypeResult:
		if ok, reason := containsMillion8TypeDepth(prog, t.Elem, seen, seenPtrs, depth+1); ok {
			return true, reason
		}
		return containsMillion8TypeDepth(prog, t.Err, seen, seenPtrs, depth+1)
	case TypeActorRef:
		if ok, reason := containsMillion8TypeDepth(prog, t.Msg, seen, seenPtrs, depth+1); ok {
			return true, reason
		}
		return containsMillion8TypeDepth(prog, t.Reply, seen, seenPtrs, depth+1)
	case TypeClosure:
		for _, p := range t.Params {
			if ok, reason := containsMillion8TypeDepth(prog, p, seen, seenPtrs, depth+1); ok {
				return true, reason
			}
		}
		if ok, reason := containsMillion8TypeDepth(prog, t.Return, seen, seenPtrs, depth+1); ok {
			return true, reason
		}
		for _, cv := range t.ClosureVariants {
			for _, f := range cv.EnvFields {
				if ok, reason := containsMillion8TypeDepth(prog, f.Type, seen, seenPtrs, depth+1); ok {
					return true, fmt.Sprintf("closure variant %s capture %s: %s", cv.Tag, f.Name, reason)
				}
			}
		}
	}
	return false, ""
}

// EffectiveABI returns ABI2 ("fari.application/2") if and only if p uses any
// MillionID, Million8<S>, BandBin, or LevelCode type or Million8 operation;
// otherwise it returns ABI ("fari.application/1").
func (p *Program) EffectiveABI() string {
	if p.UsesMillion8() {
		return ABI2
	}
	return ABI
}

// UsesMillion8 reports whether p references any MillionID, Million8<S>,
// BandBin, or LevelCode type or any Million8 literal or operation anywhere in
// its declarations, expressions, or specs.
func (p *Program) UsesMillion8() bool {
	if p == nil {
		return false
	}
	s := newMillion8Scanner(true)
	s.scanProgram(p)
	return s.found
}

func (p *Program) collectMillion8Schemas() []string {
	if p == nil {
		return nil
	}
	s := newMillion8Scanner(false)
	s.scanProgram(p)
	if len(s.schemas) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.schemas))
	for id := range s.schemas {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

type million8Scanner struct {
	stopOnFirst bool
	found       bool
	schemas     map[string]bool
	types       map[*Type]bool
	exprs       map[*Expr]bool
	stmts       map[*Stmt]bool
	pats        map[*Pattern]bool
	vnodes      map[*VNodeSpec]bool
}

func newMillion8Scanner(stopOnFirst bool) *million8Scanner {
	return &million8Scanner{
		stopOnFirst: stopOnFirst,
		schemas:     make(map[string]bool),
		types:       make(map[*Type]bool),
		exprs:       make(map[*Expr]bool),
		stmts:       make(map[*Stmt]bool),
		pats:        make(map[*Pattern]bool),
		vnodes:      make(map[*VNodeSpec]bool),
	}
}

func (s *million8Scanner) done() bool {
	return s.stopOnFirst && s.found
}

func (s *million8Scanner) markSchema(schema string) {
	s.found = true
	if !s.stopOnFirst && schema != "" {
		s.schemas[schema] = true
	}
}

func (s *million8Scanner) scanProgram(p *Program) {
	if p == nil || s.done() {
		return
	}
	for i := range p.Types {
		s.scanType(p.Types[i].Body, 0)
		if s.done() {
			return
		}
	}
	for i := range p.Effects {
		s.scanType(p.Effects[i].RequestType, 0)
		s.scanType(p.Effects[i].ResultType, 0)
		if s.done() {
			return
		}
	}
	for i := range p.Functions {
		fn := &p.Functions[i]
		for j := range fn.Params {
			s.scanType(fn.Params[j].Type, 0)
		}
		s.scanType(fn.Return, 0)
		s.scanExpr(fn.Body, 0)
		if s.done() {
			return
		}
	}
	if p.StateMachine != nil {
		sm := p.StateMachine
		s.scanType(sm.InputType, 0)
		s.scanType(sm.StateType, 0)
		s.scanType(sm.EventType, 0)
		s.scanType(sm.ReplyType, 0)
		s.scanCheckpoint(sm.Checkpoint)
		for i := range sm.Continuations {
			c := &sm.Continuations[i]
			s.scanType(c.ResumeType, 0)
			for j := range c.LiveCaptures {
				s.scanType(c.LiveCaptures[j].Type, 0)
			}
			s.scanExpr(c.Body, 0)
		}
		if s.done() {
			return
		}
	}
	for i := range p.Actors {
		a := &p.Actors[i]
		s.scanType(a.StateType, 0)
		s.scanExpr(a.InitExpr, 0)
		s.scanType(a.MessageType, 0)
		s.scanType(a.ReplyType, 0)
		for j := range a.Handlers {
			s.scanType(a.Handlers[j].ParamType, 0)
			s.scanExpr(a.Handlers[j].Body, 0)
		}
		if s.done() {
			return
		}
	}
	for i := range p.Services {
		for j := range p.Services[i].Routes {
			r := &p.Services[i].Routes[j]
			s.scanType(r.InputType, 0)
			s.scanType(r.OutputType, 0)
			s.scanType(r.ErrorType, 0)
		}
		if s.done() {
			return
		}
	}
	for i := range p.Workflows {
		wf := &p.Workflows[i]
		s.scanType(wf.InputType, 0)
		s.scanType(wf.StateType, 0)
		s.scanType(wf.OutputType, 0)
		s.scanCheckpoint(wf.Checkpoint)
		if s.done() {
			return
		}
	}
	for i := range p.Stores {
		for j := range p.Stores[i].Entities {
			e := &p.Stores[i].Entities[j]
			s.scanType(e.KeyType, 0)
			s.scanType(e.ValueType, 0)
		}
		if s.done() {
			return
		}
	}
	for i := range p.Protocols {
		for j := range p.Protocols[i].Transitions {
			s.scanType(p.Protocols[i].Transitions[j].PayloadType, 0)
		}
		if s.done() {
			return
		}
	}
	for i := range p.CLIs {
		for j := range p.CLIs[i].Commands {
			cmd := &p.CLIs[i].Commands[j]
			for k := range cmd.Args {
				s.scanType(cmd.Args[k].Type, 0)
			}
			for k := range cmd.Flags {
				s.scanType(cmd.Flags[k].Type, 0)
			}
		}
		if s.done() {
			return
		}
	}
	for i := range p.Clients {
		for j := range p.Clients[i].Endpoints {
			ep := &p.Clients[i].Endpoints[j]
			s.scanType(ep.InputType, 0)
			s.scanType(ep.OutputType, 0)
			s.scanType(ep.ErrorType, 0)
		}
		if s.done() {
			return
		}
	}
	for i := range p.UIs {
		ui := &p.UIs[i]
		for j := range ui.Components {
			c := &ui.Components[j]
			for k := range c.Props {
				s.scanType(c.Props[k].Type, 0)
			}
			s.scanType(c.StateType, 0)
			s.scanExpr(c.InitExpr, 0)
			s.scanType(c.EventType, 0)
			for k := range c.Derived {
				s.scanType(c.Derived[k].ResultType, 0)
				s.scanExpr(c.Derived[k].Expr, 0)
			}
			for k := range c.Handlers {
				s.scanType(c.Handlers[k].ParamType, 0)
				s.scanExpr(c.Handlers[k].Body, 0)
			}
			s.scanVNode(c.View, 0)
		}
		for j := range ui.Streams {
			s.scanType(ui.Streams[j].EventType, 0)
		}
		if s.done() {
			return
		}
	}
	for i := range p.Generators {
		s.scanType(p.Generators[i].OutputType, 0)
		if s.done() {
			return
		}
	}
	for i := range p.Properties {
		pr := &p.Properties[i]
		for j := range pr.Quantifiers {
			s.scanType(pr.Quantifiers[j].Type, 0)
		}
		s.scanExpr(pr.Precondition, 0)
		s.scanExpr(pr.Invariant, 0)
		if s.done() {
			return
		}
	}
	for i := range p.Scenarios {
		sc := &p.Scenarios[i]
		for j := range sc.Events {
			s.scanExpr(sc.Events[j].Payload, 0)
		}
		for j := range sc.Assertions {
			s.scanExpr(sc.Assertions[j].Expr, 0)
		}
		if s.done() {
			return
		}
	}
}

func (s *million8Scanner) scanCheckpoint(cp CheckpointSchema) {
	s.scanType(cp.StateType, 0)
	s.scanType(cp.EventType, 0)
	for i := range cp.Counters {
		s.scanType(cp.Counters[i].Type, 0)
	}
}

func (s *million8Scanner) scanType(t *Type, depth int) {
	if t == nil || depth > maxTypeDepth || s.done() || s.types[t] {
		return
	}
	s.types[t] = true
	defer delete(s.types, t)

	if IsMillion8TypeKind(t.Kind) {
		s.found = true
		if t.Kind == TypeMillion8 {
			s.markSchema(t.Name)
		}
		if s.done() {
			return
		}
	}

	s.scanType(t.Key, depth+1)
	s.scanType(t.Elem, depth+1)
	s.scanType(t.Err, depth+1)
	s.scanType(t.Priority, depth+1)
	s.scanType(t.Return, depth+1)
	s.scanType(t.Msg, depth+1)
	s.scanType(t.Reply, depth+1)
	for _, e := range t.Elems {
		s.scanType(e, depth+1)
	}
	for i := range t.Fields {
		s.scanType(t.Fields[i].Type, depth+1)
	}
	for i := range t.Variants {
		for j := range t.Variants[i].Fields {
			s.scanType(t.Variants[i].Fields[j].Type, depth+1)
		}
	}
	for _, p := range t.Params {
		s.scanType(p, depth+1)
	}
	for i := range t.ClosureVariants {
		for j := range t.ClosureVariants[i].EnvFields {
			s.scanType(t.ClosureVariants[i].EnvFields[j].Type, depth+1)
		}
	}
}

func (s *million8Scanner) scanExpr(e *Expr, depth int) {
	if e == nil || depth > maxWalkDepth || s.done() || s.exprs[e] {
		return
	}
	s.exprs[e] = true
	defer delete(s.exprs, e)

	if e.Kind == ExprMillion8Op || e.ConstKind == ConstMillion8 || e.Million8Op != "" || len(e.Million8IDs) > 0 || e.Million8Schema != "" {
		s.found = true
		if e.Million8Schema != "" {
			s.markSchema(e.Million8Schema)
		}
		if e.ConstKind == ConstMillion8 || e.Million8Op == M8Word8 || e.Million8Op == M8Unpack8 || e.Million8Op == M8Parse8 || e.Million8Op == M8AsRaw {
			s.markSchema(million8cat.SchemaRaw)
		}
		if s.done() {
			return
		}
	}

	s.scanType(e.Type, 0)
	for _, ta := range e.TypeArgs {
		s.scanType(ta, 0)
	}
	for _, sub := range []*Expr{e.Target, e.Cond, e.Then, e.Else, e.Value, e.Left, e.Right, e.Body, e.Init, e.Step, e.Closure, e.KeyFn, e.CompArg} {
		s.scanExpr(sub, depth+1)
	}
	for _, a := range e.Args {
		s.scanExpr(a, depth+1)
	}
	for i := range e.Inits {
		s.scanType(e.Inits[i].Type, 0)
		s.scanExpr(e.Inits[i].Value, depth+1)
	}
	for i := range e.Fields {
		s.scanExpr(e.Fields[i].Value, depth+1)
	}
	for i := range e.Captures {
		s.scanType(e.Captures[i].Type, 0)
		s.scanExpr(e.Captures[i].Value, depth+1)
	}
	for i := range e.Params {
		s.scanType(e.Params[i].Type, 0)
	}
	for i := range e.Arms {
		s.scanExpr(e.Arms[i].Guard, depth+1)
		s.scanExpr(e.Arms[i].Body, depth+1)
		s.scanPattern(e.Arms[i].Pattern, depth+1)
	}
	for i := range e.SelectArms {
		s.scanExpr(e.SelectArms[i].Source, depth+1)
		s.scanExpr(e.SelectArms[i].Guard, depth+1)
		s.scanExpr(e.SelectArms[i].Body, depth+1)
	}
	for i := range e.Branches {
		s.scanExpr(e.Branches[i].Expr, depth+1)
	}
	for _, st := range e.Stmts {
		s.scanStmt(st, depth+1)
	}
}

func (s *million8Scanner) scanStmt(st *Stmt, depth int) {
	if st == nil || depth > maxWalkDepth || s.done() || s.stmts[st] {
		return
	}
	s.stmts[st] = true
	defer delete(s.stmts, st)

	s.scanType(st.Type, 0)
	s.scanExpr(st.Value, depth+1)
	s.scanExpr(st.Expr, depth+1)
	s.scanExpr(st.Cond, depth+1)
	for _, sub := range st.Then {
		s.scanStmt(sub, depth+1)
	}
	for _, sub := range st.Else {
		s.scanStmt(sub, depth+1)
	}
	for _, sub := range st.Body {
		s.scanStmt(sub, depth+1)
	}
	for i := range st.Arms {
		s.scanExpr(st.Arms[i].Guard, depth+1)
		s.scanExpr(st.Arms[i].Body, depth+1)
		s.scanPattern(st.Arms[i].Pattern, depth+1)
	}
}

func (s *million8Scanner) scanPattern(p *Pattern, depth int) {
	if p == nil || depth > maxWalkDepth || s.done() || s.pats[p] {
		return
	}
	s.pats[p] = true
	defer delete(s.pats, p)

	s.scanExpr(p.Const, depth+1)
	s.scanExpr(p.Low, depth+1)
	s.scanExpr(p.High, depth+1)
	for _, sub := range p.Sub {
		s.scanPattern(sub, depth+1)
	}
	for i := range p.Fields {
		s.scanPattern(p.Fields[i].Pattern, depth+1)
	}
}

func (s *million8Scanner) scanVNode(v *VNodeSpec, depth int) {
	if v == nil || depth > maxWalkDepth || s.done() || s.vnodes[v] {
		return
	}
	s.vnodes[v] = true
	defer delete(s.vnodes, v)

	s.scanExpr(v.Expr, 0)
	s.scanExpr(v.Cond, 0)
	s.scanExpr(v.KeyExpr, 0)
	s.scanExpr(v.ItemsExpr, 0)
	for _, ae := range v.Attrs {
		s.scanExpr(ae, 0)
	}
	for _, ch := range v.Children {
		s.scanVNode(ch, depth+1)
	}
	for _, el := range v.Else {
		s.scanVNode(el, depth+1)
	}
	if v.VirtualList != nil {
		s.scanExpr(v.VirtualList.ItemsExpr, 0)
		s.scanExpr(v.VirtualList.KeyExpr, 0)
		s.scanVNode(v.VirtualList.Template, depth+1)
	}
	if v.Table != nil {
		s.scanExpr(v.Table.RowKeyExpr, 0)
		s.scanExpr(v.Table.RowsExpr, 0)
		for i := range v.Table.Columns {
			s.scanExpr(v.Table.Columns[i].Cell, 0)
		}
	}
	if v.Dialog != nil {
		s.scanExpr(v.Dialog.OpenExpr, 0)
		for _, ch := range v.Dialog.Children {
			s.scanVNode(ch, depth+1)
		}
	}
	if v.Form != nil {
		for i := range v.Form.Fields {
			s.scanType(v.Form.Fields[i].ValueType, 0)
		}
	}
	if v.SVG != nil {
		for _, ch := range v.SVG.Elements {
			s.scanVNode(ch, depth+1)
		}
	}
	if v.Canvas != nil {
		s.scanExpr(v.Canvas.DrawExpr, 0)
	}
}
