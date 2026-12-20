// Package surface checks the terminal "export surface" declaration of a Fari 4
// module and lowers it to a finite HTML plan shared by Go and browsers.
// It has no host capabilities. It neither evaluates user code nor mounts a view.
package surface

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

const (
	ABI             = "fari.html/1"
	MachineABI      = "fari.html/2"
	SurfaceV3ABI    = "fari.html/3"
	MaxMachineBytes = 32 << 10
	MaxMachinePairs = 256
	MaxMachineDepth = 8
	Profile         = "dashboard-v1"
	ProfileV3       = "surface-v3"
	MaxPlan         = 32 << 10
	MaxModel        = 256 << 10
	MaxModelValues  = 8192
	MaxIntentValues = 256
	MaxHTML         = 256 << 10
	MaxBindings     = 96 << 10
	MaxElements     = 80
	MaxActions      = 64
	MaxDepth        = 8
	MaxWindow       = 64
	MaxLabel        = 256
	MaxText         = 4096
	MaxLoops        = 8
	MaxSvgChildren  = 64
)

// ProfileLimits holds the static compile-time and runtime resource ceilings
// associated with a surface profile ("dashboard-v1" or "surface-v3").
type ProfileLimits struct {
	Profile         string
	MaxPlan         int
	MaxModel        int
	MaxModelValues  int
	MaxIntentValues int
	MaxHTML         int
	MaxBindings     int
	MaxElements     int
	MaxActions      int
	MaxDepth        int
	MaxWindow       int
	MaxLoops        int
	MaxLabel        int
	MaxText         int
	MaxSvgChildren  int
	MaxMachineBytes int
	MaxMachinePairs int
	MaxMachineDepth int
}

// LimitsFor returns the resource limits for profile. Unrecognized profiles
// fall back to the conservative dashboard-v1 limits.
func LimitsFor(profile string) ProfileLimits {
	if profile == ProfileV3 {
		return ProfileLimits{
			Profile:         ProfileV3,
			MaxPlan:         64 << 10,
			MaxModel:        MaxModel,
			MaxModelValues:  16384,
			MaxIntentValues: MaxIntentValues,
			MaxHTML:         512 << 10,
			MaxBindings:     128 << 10,
			MaxElements:     512,
			MaxActions:      256,
			MaxDepth:        16,
			MaxWindow:       MaxWindow,
			MaxLoops:        MaxLoops,
			MaxLabel:        MaxLabel,
			MaxText:         MaxText,
			MaxSvgChildren:  MaxSvgChildren,
			MaxMachineBytes: MaxMachineBytes,
			MaxMachinePairs: MaxMachinePairs,
			MaxMachineDepth: MaxMachineDepth,
		}
	}
	return ProfileLimits{
		Profile:         Profile,
		MaxPlan:         MaxPlan,
		MaxModel:        MaxModel,
		MaxModelValues:  MaxModelValues,
		MaxIntentValues: MaxIntentValues,
		MaxHTML:         MaxHTML,
		MaxBindings:     MaxBindings,
		MaxElements:     MaxElements,
		MaxActions:      MaxActions,
		MaxDepth:        MaxDepth,
		MaxWindow:       MaxWindow,
		MaxLoops:        1,
		MaxLabel:        MaxLabel,
		MaxText:         MaxLabel,
		MaxSvgChildren:  0,
		MaxMachineBytes: MaxMachineBytes,
		MaxMachinePairs: MaxMachinePairs,
		MaxMachineDepth: MaxMachineDepth,
	}
}

// Program retains the exact pure Fari prefix and its independently rechecked
// core module. PlanJSON contains no runtime model or host-specific bindings.
type Program struct {
	ABI                  string
	Profile              string
	Limits               ProfileLimits
	Machine              *Machine
	Base, PlanJSON       []byte
	Entry, Input, Intent string
	Module               *spec.ModuleIR
	Bounds               Bounds
}

type plan struct {
	Machine *Machine                     `json:"machine,omitempty"`
	ABI     string                       `json:"abi"`
	Profile string                       `json:"profile"`
	Entry   string                       `json:"entry"`
	Input   string                       `json:"input"`
	Intent  string                       `json:"intent"`
	Types   map[string]any               `json:"types"`
	Tables  map[string]map[string]string `json:"tables"`
	Body    []any                        `json:"body"`
}

type compiler struct {
	plan           plan
	limits         ProfileLimits
	ts             []spec.Token
	pos            int
	defs           map[string]spec.Decl
	types          map[string]*typ
	helpers        map[string]*spec.RefrainDecl
	tableInput     map[string]*typ
	inLoop         bool
	loopCount      int
	components     map[string]component
	componentStack map[string]bool
	expansions     int
}

func declaration(ts []spec.Token) int {
	for i := 0; i+1 < len(ts); i++ {
		if ts[i].Kind == spec.TokExport && ts[i+1].Raw == "surface" {
			return i
		}
	}
	return -1
}

// IsSurface recognizes the token pair, ignoring comments and string literals.
func IsSurface(src []byte) bool {
	if !bytes.Contains(src, []byte("surface")) || !syntax.IsFari4(src) {
		return false
	}
	ts, _ := syntax.Lex(spec.NewSourceFile("", src), spec.DefaultProfile())
	return declaration(ts) >= 0
}

// Compile checks one Fari 4 module. The surface is parsed after the ordinary
// declarations so that all helper signatures, bodies and effects have already
// been checked by the core. Only explicitly supported shapes can be lowered.
func Compile(src []byte) (result *Program, err error) {
	// Abort on the first local syntax or admission error. Never convert an
	// unexpected compiler panic into a user diagnostic.
	defer func() {
		if v := recover(); v != nil {
			d, ok := v.(*spec.Diag)
			if !ok {
				panic(v)
			}
			result, err = nil, d
		}
	}()
	prof := spec.DefaultProfile()
	prof.Target = spec.TargetGoLibrary
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "HTML requires a fari 4 module")
	}
	ts, ds := syntax.Lex(spec.NewSourceFile("", src), prof)
	if ds.HasErrors() {
		return nil, ds.Err()
	}
	n := declaration(ts)
	if n < 0 {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "expected one export surface declaration")
	}
	if n == 0 || ts[n-1].Kind != spec.TokNewline {
		return nil, spec.NewDiag(spec.ErrSyntax, ts[n].Span, "surface declaration must start on its own line")
	}
	start := componentStart(src, ts, n, prof)
	base := bytes.Clone(src[:ts[start].Span.Start.Offset])
	file, ds := syntax.Parse(base, "", prof)
	if ds.HasErrors() {
		return nil, ds.Err()
	}
	registry := spelling.NewRegistry()
	deps := spec.CheckerDeps{
		Bounds:   bounds.NewProver(),
		Uses:     uses.NewChecker(),
		Sessions: sessions.NewChecker(),
		Codecs:   registry,
		Cost:     cost.NewAnalyzer(),
	}
	mod, ds := core.Check(file, deps, prof)
	if ds.HasErrors() {
		return nil, ds.Err()
	}
	registry.RegisterModule(mod)
	if ds = core.Recheck(mod, deps, prof); ds.HasErrors() {
		return nil, ds.Err()
	}
	p := &compiler{
		ts:         ts[n:],
		plan:       plan{ABI: ABI, Profile: Profile, Types: map[string]any{}, Tables: map[string]map[string]string{}},
		limits:     LimitsFor(Profile),
		defs:       map[string]spec.Decl{},
		types:      map[string]*typ{},
		helpers:    map[string]*spec.RefrainDecl{},
		tableInput: map[string]*typ{},
	}
	p.components = map[string]component{}
	p.componentStack = map[string]bool{}
	if start < n {
		p.ts = ts[start:]
		p.readComponents()
	}
	p.expect("export")
	p.expect("surface")
	p.plan.Entry = p.ident(false)
	p.expect("(")
	param := p.ident(false)
	p.expect(":")
	p.plan.Input = p.ident(true)
	p.expect(")")
	p.expect("emits")
	p.plan.Intent = p.ident(true)
	p.collect(file, mod)
	if p.take("using") {
		p.plan.ABI = MachineABI
		p.plan.Machine = p.machineHeader()
	}
	if p.take("profile") {
		tok := p.cur()
		if tok.Kind != spec.TokString {
			fail(spec.ErrSyntax, tok.Span, "expected surface profile string literal")
		}
		p.pos++
		profName, e := strconv.Unquote(tok.Raw)
		if e != nil {
			fail(spec.ErrSyntax, tok.Span, "invalid surface profile string")
		}
		switch profName {
		case Profile:
			p.plan.Profile = Profile
			p.limits = LimitsFor(Profile)
		case ProfileV3:
			p.plan.Profile = ProfileV3
			p.plan.ABI = SurfaceV3ABI
			p.limits = LimitsFor(ProfileV3)
		default:
			fail(spec.ErrTarget, tok.Span, "unsupported surface profile %q", profName)
		}
	}
	p.newline()
	in := p.named(p.plan.Input, ts[n].Span, 0)
	out := p.named(p.plan.Intent, ts[n].Span, 0)
	if in.kind != "record" || out.kind != "choice" {
		fail(spec.ErrType, ts[n].Span, "surface requires a record input and a closed intent choice")
	}
	if in.size > p.limits.MaxModel {
		fail(spec.ErrBudget, ts[n].Span, "encoded input may exceed %d bytes", p.limits.MaxModel)
	}
	if in.values > p.limits.MaxModelValues || out.values > p.limits.MaxIntentValues {
		fail(spec.ErrBudget, ts[n].Span, "surface exceeds %d model values or %d intent values", p.limits.MaxModelValues, p.limits.MaxIntentValues)
	}
	if p.plan.Machine != nil {
		p.lowerMachine(out)
	}
	env := scope{param: {"m", in}}
	body, b := p.block(env, 0, 0, "")
	p.expect("end")
	p.skip()
	if p.cur().Kind != spec.TokEOF {
		fail(spec.ErrSyntax, p.cur().Span, "surface must be the last declaration")
	}
	p.validateComponents()
	p.plan.Body = body
	b.check(ts[n].Span, p.limits)
	if d := checkAdapter(ts[n].Span, b.Actions > 0, p.plan.Machine != nil, p.plan.Profile, b.EventMask); d != nil {
		return nil, d
	}
	data, e := json.Marshal(p.plan)
	if e != nil {
		return nil, e
	}
	if len(data) > p.limits.MaxPlan {
		fail(spec.ErrBudget, ts[n].Span, "surface plan exceeds %d bytes", p.limits.MaxPlan)
	}
	return &Program{
		ABI: p.plan.ABI, Profile: p.plan.Profile, Limits: p.limits,
		Machine: p.plan.Machine, Base: base, PlanJSON: data, Module: mod, Bounds: b.Bounds,
		Entry: p.plan.Entry, Input: p.plan.Input, Intent: p.plan.Intent,
	}, nil
}

const (
	evActivate uint8 = 1 << iota
	evInput
	evChange
	evSubmit
	evDismiss
)

func buildAdapterGraph(sp spec.Span, actions, machine bool, profile string, eventMask uint8) ([]spec.ActivationNode, []spec.ActivationEdge) {
	nodes := []spec.ActivationNode{{ID: "tick"}, {ID: "commit"}}
	edges := []spec.ActivationEdge{{From: "tick", To: "commit", FanOut: 1}}
	for _, root := range []string{"attach", "input", "show", "loss"} {
		nodes = append(nodes, spec.ActivationNode{ID: root, ExternalRoot: true})
		edges = append(edges, spec.ActivationEdge{From: root, To: "tick", FanOut: 1})
	}
	if actions {
		nodes = append(nodes, spec.ActivationNode{ID: "intent"})
		if profile != ProfileV3 {
			nodes = append(nodes, spec.ActivationNode{ID: "activate", ExternalRoot: true})
			edges = append(edges, spec.ActivationEdge{From: "activate", To: "intent", FanOut: 1})
		} else {
			if eventMask == 0 || (eventMask&evActivate) != 0 {
				nodes = append(nodes, spec.ActivationNode{ID: "activate", ExternalRoot: true})
				edges = append(edges, spec.ActivationEdge{From: "activate", To: "intent", FanOut: 1})
			}
			for _, ev := range []struct {
				bit uint8
				id  string
			}{
				{evInput, "event:input"},
				{evChange, "event:change"},
				{evSubmit, "event:submit"},
				{evDismiss, "event:dismiss"},
			} {
				if (eventMask & ev.bit) != 0 {
					nodes = append(nodes, spec.ActivationNode{ID: ev.id, ExternalRoot: true})
					edges = append(edges, spec.ActivationEdge{From: ev.id, To: "intent", FanOut: 1})
				}
			}
		}
	}
	if machine {
		// A user gesture or a separately accepted external event can change
		// state once. Neither projection nor commit may dispatch another event.
		nodes = append(nodes, spec.ActivationNode{ID: "external-event", ExternalRoot: true}, spec.ActivationNode{ID: "transition"})
		edges = append(edges, spec.ActivationEdge{From: "external-event", To: "transition", FanOut: 1}, spec.ActivationEdge{From: "transition", To: "tick", FanOut: 1})
		if actions {
			edges = append(edges, spec.ActivationEdge{From: "intent", To: "transition", FanOut: 1})
		}
	}
	return nodes, edges
}

// The only reactions offered by dashboard-v1 / surface-v3. Activation starts at
// a real user gesture. A renderer can never synthesize a new input from a commit.
func checkAdapter(sp spec.Span, actions, machine bool, profile string, eventMask uint8) *spec.Diag {
	nodes, edges := buildAdapterGraph(sp, actions, machine, profile, eventMask)
	return cost.NewAnalyzer().CheckCausalGraph(nodes, edges, sp)
}

func fail(code spec.DiagCode, sp spec.Span, f string, args ...any) {
	panic(spec.NewDiag(code, sp, f, args...))
}
