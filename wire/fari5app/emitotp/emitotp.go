// Package emitotp implements the P3 Erlang/OTP Actor & Supervision Emitter
// (plus typed Elixir client wrapper) for the Fari 5 Application Profile
// (fari.application/1).
//
// All emissions gate strictly through caps.Admit(prog, caps.TargetErlangOTP)
// so unsupported types, effects, ops, and reserved identifiers fail closed at
// their exact source spans.
package emitotp

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

var erlModuleRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,254}$`)

var erlReservedKeywords = []string{
	"after", "and", "andalso", "band", "begin", "bnot", "bor", "bsl", "bsr", "bxor",
	"case", "catch", "cond", "div", "end", "fun", "if", "let", "not", "of", "or",
	"orelse", "receive", "rem", "try", "when", "xor",
}

// Options configures Erlang/OTP and Elixir client emission.
type Options struct {
	// Module overrides the Erlang module atom (defaults to prog.Module normalized).
	Module string
	// ElixirModule overrides the generated Elixir wrapper module name
	// (defaults to "Fari.App." + CamelCase(Module)).
	ElixirModule string
	// Registry overrides the target capability registry (defaults to caps.Default()).
	Registry *caps.Registry
	// Verified supplies a precomputed *ir.VerifyResult to avoid redundant IR verification.
	Verified *ir.VerifyResult
}

// Output holds the emitted Erlang/OTP source, Elixir client wrapper, digests,
// and capability admission report.
type Output struct {
	Module           string                `json:"module"`
	SupervisorModule string                `json:"supervisor_module"`
	ElixirModule     string                `json:"elixir_module"`
	Erlang           []byte                `json:"erlang"`
	SupervisorErlang []byte                `json:"supervisor_erlang"`
	Elixir           []byte                `json:"elixir"`
	SourceDigest     string                `json:"source_digest"`
	InterfaceDigest  string                `json:"interface_digest"`
	PlanDigest       string                `json:"plan_digest"`
	Admission        *caps.AdmissionReport `json:"admission"`
	Actors           []string              `json:"actors,omitempty"`
	Supervisors      []string              `json:"supervisors,omitempty"`
}

// Emit validates prog via ir.Verify and caps.Admit(..., caps.TargetErlangOTP)
// and emits deterministic Erlang/OTP gen_server + supervisor code plus an
// Elixir client wrapper.
func Emit(prog *ir.Program, opts Options) (*Output, error) {
	if prog == nil {
		return nil, ir.DiagList{ir.NewDiag(ir.ErrTarget, ir.Span{}, "erlang_otp target requires non-nil Program").WithTarget(string(caps.TargetErlangOTP))}
	}
	reg := opts.Registry
	if reg == nil {
		reg = caps.Default()
	}
	var (
		adm   *caps.AdmissionReport
		vr    *ir.VerifyResult
		diags ir.DiagList
	)
	if opts.Verified != nil {
		vr = opts.Verified
		adm, diags = reg.AdmitPreverified(prog, caps.TargetErlangOTP, vr)
	} else {
		adm, vr, diags = reg.AdmitWithVerify(prog, caps.TargetErlangOTP)
	}
	if diags.HasErrors() || adm == nil || !adm.Admitted {
		return nil, diags
	}
	if prog.UsesMillion8() {
		return nil, ir.DiagList{ir.NewDiag(ir.ErrTarget, ir.Span{}, "target %s does not support Million8 decoding/types", caps.TargetErlangOTP).WithTarget(string(caps.TargetErlangOTP))}
	}

	modName := opts.Module
	if modName == "" {
		modName = prog.Module
	}
	if !erlModuleRe.MatchString(modName) || slices.Contains(erlReservedKeywords, modName) {
		return nil, ir.DiagList{ir.NewDiag(ir.ErrTarget, ir.Span{}, "invalid Erlang module name %q (must match ^[a-z][a-z0-9_]{0,254}$ and not be reserved)", modName).WithTarget(string(caps.TargetErlangOTP))}
	}

	exMod := opts.ElixirModule
	if exMod == "" {
		exMod = "Fari.App." + camelModuleName(modName)
	}

	if vr == nil || !vr.Valid || vr.Diagnostics.HasErrors() {
		if vr != nil && vr.Diagnostics.HasErrors() {
			return nil, vr.Diagnostics
		}
		return nil, ir.DiagList{ir.NewDiag(ir.ErrTarget, ir.Span{}, "target %s requires valid verified IR", caps.TargetErlangOTP).WithTarget(string(caps.TargetErlangOTP))}
	}

	em := newEmitter(prog, modName, exMod, vr)
	em.validateProgram()
	if em.diags.HasErrors() {
		return nil, em.diags.Sort()
	}
	erlBytes, ediags := em.emitErlang()
	if ediags.HasErrors() {
		return nil, ediags
	}
	supMod := modName + "_sup"
	supBytes := em.emitSupervisorErlang(supMod)
	exBytes, xdiags := em.emitElixir()
	if xdiags.HasErrors() {
		return nil, xdiags
	}

	actors := make([]string, len(prog.Actors))
	for i, a := range prog.Actors {
		actors[i] = a.Name
	}
	sups := make([]string, len(prog.Supervisors))
	for i, s := range prog.Supervisors {
		sups[i] = s.Name
	}

	return &Output{
		Module:           modName,
		SupervisorModule: supMod,
		ElixirModule:     exMod,
		Erlang:           erlBytes,
		SupervisorErlang: supBytes,
		Elixir:           exBytes,
		SourceDigest:     vr.SourceDigest,
		InterfaceDigest:  vr.InterfaceDigest,
		PlanDigest:       vr.PlanDigest,
		Admission:        adm,
		Actors:           actors,
		Supervisors:      sups,
	}, nil
}

// EmitBytes is a convenience wrapper returning the generated Erlang (.erl) and
// Elixir (.ex) bytes for module.
func EmitBytes(prog *ir.Program, module string) (erl []byte, ex []byte, err error) {
	out, err := Emit(prog, Options{Module: module})
	if err != nil {
		return nil, nil, err
	}
	return out.Erlang, out.Elixir, nil
}

func camelModuleName(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		if len(p) > 1 {
			b.WriteString(p[1:])
		}
	}
	if b.Len() == 0 {
		return "Actor"
	}
	return b.String()
}

type loopFrame struct {
	label     string
	initNames []string
	mutNames  []string
	shadowed  map[string]string
}

type emitter struct {
	prog      *ir.Program
	module    string
	elixirMod string
	verify    *ir.VerifyResult
	types     map[string]*ir.Type
	funcs     map[string]*ir.FuncDecl
	effects   map[string]*ir.EffectDecl
	actors    map[string]*ir.ActorDecl
	diags     ir.DiagList
	vars      map[string]string
	varTypes  map[string]*ir.Type
	loopStack []loopFrame
	nextVar   int
	earlyRet  bool
	propCatch bool
}

func newEmitter(prog *ir.Program, module, elixirMod string, vr *ir.VerifyResult) *emitter {
	e := &emitter{
		prog:      prog,
		module:    module,
		elixirMod: elixirMod,
		verify:    vr,
		types:     make(map[string]*ir.Type, len(prog.Types)),
		funcs:     make(map[string]*ir.FuncDecl, len(prog.Functions)),
		effects:   make(map[string]*ir.EffectDecl, len(prog.Effects)),
		actors:    make(map[string]*ir.ActorDecl, len(prog.Actors)),
		vars:      make(map[string]string),
		varTypes:  make(map[string]*ir.Type),
	}
	for i := range prog.Types {
		td := &prog.Types[i]
		if td.Body != nil {
			e.types[td.Name] = td.Body
		}
	}
	for i := range prog.Functions {
		fn := &prog.Functions[i]
		e.funcs[fn.Name] = fn
	}
	for i := range prog.Effects {
		ef := &prog.Effects[i]
		e.effects[ef.Name] = ef
	}
	for i := range prog.Actors {
		a := &prog.Actors[i]
		e.actors[a.Name] = a
	}
	return e
}

func (e *emitter) fail(sp ir.Span, format string, args ...any) string {
	e.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "erlang_otp: "+format, args...).WithTarget(string(caps.TargetErlangOTP)))
	return "undefined"
}

func (e *emitter) validateProgram() {
	checkType := func(t *ir.Type, sp ir.Span) {
		if t == nil {
			return
		}
		var walkT func(*ir.Type, map[string]bool)
		walkT = func(cur *ir.Type, seen map[string]bool) {
			if cur == nil {
				return
			}
			useSp := sp
			if !cur.Span.IsZero() {
				useSp = cur.Span
			}
			switch cur.Kind {
			case ir.TypeFloat64, ir.TypeChannel, ir.TypeHostHandle:
				e.fail(useSp, "unsupported type %s on erlang_otp", cur.Kind)
				return
			}
			for _, sub := range []*ir.Type{cur.Key, cur.Elem, cur.Err, cur.Priority, cur.Return, cur.Msg, cur.Reply} {
				walkT(sub, seen)
			}
			for _, sub := range cur.Elems {
				walkT(sub, seen)
			}
			for _, sub := range cur.Params {
				walkT(sub, seen)
			}
			for _, f := range cur.Fields {
				walkT(f.Type, seen)
			}
			for _, vr := range cur.Variants {
				for _, f := range vr.Fields {
					walkT(f.Type, seen)
				}
			}
			for _, cv := range cur.ClosureVariants {
				for _, f := range cv.EnvFields {
					walkT(f.Type, seen)
				}
			}
			if cur.Kind == ir.TypeNamed && !seen[cur.Name] {
				if body, ok := e.types[cur.Name]; ok && body != nil {
					seen[cur.Name] = true
					walkT(body, seen)
				}
			}
		}
		walkT(t, map[string]bool{})
	}
	checkExprTree := func(root *ir.Expr) {
		if root == nil {
			return
		}
		ir.WalkExpr(root, func(ex *ir.Expr) bool {
			if ex == nil {
				return false
			}
			checkType(ex.Type, ex.Span)
			for _, ta := range ex.TypeArgs {
				checkType(ta, ex.Span)
			}
			for _, st := range ex.Stmts {
				if st == nil {
					continue
				}
				checkType(st.Type, st.Span)
				if st.Kind == ir.StmtDeferCompensate {
					if e.effects[st.Compensator] == nil && e.funcs[st.Compensator] == nil {
						e.fail(st.Span, "defer_compensate references undeclared compensator %q", st.Compensator)
					}
				}
			}
			switch ex.Kind {
			case ir.ExprConst:
				if ex.ConstKind == ir.ConstFloat64 {
					e.fail(ex.Span, "Float64 constant is unsupported on erlang_otp")
				}
			case ir.ExprUnary:
				if ex.UnaryOp == ir.OpFloatIsNaN || ex.UnaryOp == ir.OpFloatIsInf {
					e.fail(ex.Span, "unary op %q is unsupported on erlang_otp", ex.UnaryOp)
				}
			case ir.ExprRegexOp:
				e.fail(ex.Span, "regex op %q is unsupported on erlang_otp", ex.RegexOp)
			case ir.ExprCall:
				fn := e.funcs[ex.Name]
				if fn == nil {
					e.fail(ex.Span, "call references undeclared function %q", ex.Name)
				} else if len(fn.Params) != len(ex.Args) {
					e.fail(ex.Span, "call to %q expects %d args, got %d", ex.Name, len(fn.Params), len(ex.Args))
				}
			case ir.ExprPerform:
				if e.effects[ex.Effect] == nil {
					e.fail(ex.Span, "perform references undeclared effect %q", ex.Effect)
				}
			case ir.ExprSpawn:
				if e.actors[ex.Actor] == nil {
					e.fail(ex.Span, "spawn references undeclared actor %q", ex.Actor)
				}
			case ir.ExprSend:
				if ex.Target != nil && ex.Target.Type != nil {
					if rt := e.resolveType(ex.Target.Type); rt != nil && rt.Kind == ir.TypeChannel {
						e.fail(ex.Span, "send over Channel is unsupported on erlang_otp; use ActorRef")
					}
				}
			case ir.ExprSelect:
				if len(ex.SelectArms) == 0 {
					e.fail(ex.Span, "select requires at least one arm")
				}
				for _, arm := range ex.SelectArms {
					if arm.Source != nil && arm.Source.Type != nil {
						if rt := e.resolveType(arm.Source.Type); rt != nil && rt.Kind == ir.TypeChannel {
							e.fail(arm.Span, "select over Channel source %q is unsupported on erlang_otp", arm.Name)
						}
					}
				}
			case ir.ExprCompensate:
				if e.effects[ex.Compensator] == nil && e.funcs[ex.Compensator] == nil {
					e.fail(ex.Span, "compensate references undeclared compensator %q", ex.Compensator)
				}
			case ir.ExprCollectionOp:
				if ex.CollOp == ir.CollSeqSort && ex.Name != "" {
					fn := e.funcs[ex.Name]
					if fn == nil {
						e.fail(ex.Span, "seq_sort references undeclared function %q", ex.Name)
					} else if len(fn.Params) != 1 && len(fn.Params) != 2 {
						e.fail(ex.Span, "seq_sort function %q must take 1 or 2 args, got %d", ex.Name, len(fn.Params))
					}
				}
			case ir.ExprRace, ir.ExprJoin, ir.ExprQuorum:
				for _, br := range ex.Branches {
					if name, sp, found := firstOuterAssignInExpr(br.Expr, nil); found {
						e.fail(sp, "assignment to outer variable %q inside concurrent %s branch %q is unsupported on erlang_otp", name, ex.Kind, br.Name)
					}
				}
			}
			return true
		})
	}
	for _, td := range e.prog.Types {
		checkType(td.Body, td.Span)
	}
	for _, ef := range e.prog.Effects {
		checkType(ef.RequestType, ef.Span)
		checkType(ef.ResultType, ef.Span)
	}
	for _, fn := range e.prog.Functions {
		for _, p := range fn.Params {
			checkType(p.Type, p.Span)
		}
		checkType(fn.Return, fn.Span)
		checkExprTree(fn.Body)
	}
	for _, a := range e.prog.Actors {
		checkType(a.StateType, a.Span)
		checkType(a.MessageType, a.Span)
		checkType(a.ReplyType, a.Span)
		checkExprTree(a.InitExpr)
		for _, h := range a.Handlers {
			checkType(h.ParamType, h.Span)
			checkExprTree(h.Body)
		}
	}
	if sm := e.prog.StateMachine; sm != nil {
		checkType(sm.InputType, sm.Span)
		checkType(sm.StateType, sm.Span)
		checkType(sm.EventType, sm.Span)
		checkType(sm.ReplyType, sm.Span)
		for _, cont := range sm.Continuations {
			checkType(cont.ResumeType, cont.Span)
			for _, lf := range cont.LiveCaptures {
				checkType(lf.Type, lf.Span)
			}
			checkExprTree(cont.Body)
		}
	}
	for _, sup := range e.prog.Supervisors {
		for _, ch := range sup.Children {
			if e.actors[ch.Actor] == nil {
				e.fail(ch.Span, "supervisor child %q references undeclared actor %q", ch.Name, ch.Actor)
			}
		}
	}
}

func (e *emitter) freshVar(hint string) string {
	e.nextVar++
	clean := sanitizeErlIdent(hint)
	if clean == "" {
		return fmt.Sprintf("_F%d", e.nextVar)
	}
	return fmt.Sprintf("_F%d_%s", e.nextVar, clean)
}

func (e *emitter) bind(name string) string {
	v := e.freshVar(name)
	e.vars[name] = v
	return v
}

func sanitizeErlIdent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func otpAtom(name string) string {
	escaped := strings.ReplaceAll(name, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	return "'" + escaped + "'"
}
