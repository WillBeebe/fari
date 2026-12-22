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
	adm, diags := reg.Admit(prog, caps.TargetErlangOTP)
	if diags.HasErrors() || !adm.Admitted {
		return nil, diags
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

	vr, vdiags := ir.Verify(prog)
	if vdiags.HasErrors() {
		return nil, vdiags
	}

	em := newEmitter(prog, modName, exMod, vr)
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
