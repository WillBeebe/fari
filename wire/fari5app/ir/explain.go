package ir

import (
	"fmt"
	"sort"
)

// BoundedLoopInfo summarizes static work bounds on Fold and Repeat nodes.
type BoundedLoopInfo struct {
	Function  string `json:"function"`
	Kind      string `json:"kind"` // fold | repeat
	MaxSteps  uint64 `json:"max_steps"`
	EarlyExit bool   `json:"early_exit,omitempty"`
	Span      Span   `json:"span,omitempty"`
}

// OwnershipEvent records static ownership transfers and linear/affine discharges.
type OwnershipEvent struct {
	Scope  string        `json:"scope"`
	Action string        `json:"action"` // bind, move, copy, drop, spend
	Name   string        `json:"name"`
	Type   string        `json:"type"`
	Use    UseDiscipline `json:"use"`
	Span   Span          `json:"span,omitempty"`
}

// CheckpointExplain summarizes serializability verification for checkpoints and continuations.
type CheckpointExplain struct {
	Name         string   `json:"name"`
	Serializable bool     `json:"serializable"`
	Fields       []string `json:"fields,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Span         Span     `json:"span,omitempty"`
}

// CoverageSummary reports pattern-matching exhaustiveness per match expression.
type CoverageSummary struct {
	Function   string `json:"function"`
	Arms       int    `json:"arms"`
	HasGuard   bool   `json:"has_guard,omitempty"`
	Exhaustive bool   `json:"exhaustive"`
	Span       Span   `json:"span,omitempty"`
}

// WorkBoundSummary aggregates static capacity and work ceilings across a verified Program.
type WorkBoundSummary struct {
	MaxSteps                 uint64 `json:"max_steps"`
	MaxCollectionCap         uint64 `json:"max_collection_cap"`
	MaxEffectCalls           uint64 `json:"max_effect_calls"`
	MaxPendingTickets        uint64 `json:"max_pending_tickets"`
	MaxActors                int    `json:"max_actors"`
	DefunctionalizedClosures int    `json:"defunctionalized_closures"`
	UsesFloat64              bool   `json:"uses_float64"`
	UsesMillion8             bool   `json:"uses_million8,omitempty"`
}

// ExplainReport exposes deterministic compiler provenance, bounds, effects,
// ownership transfers, checkpoint serializability, and coverage summaries.
type ExplainReport struct {
	ABI                   string              `json:"abi"`
	Module                string              `json:"module"`
	SourceDigest          string              `json:"source_digest"`
	CanonicalSourceDigest string              `json:"canonical_source_digest"`
	InterfaceDigest       string              `json:"interface_digest"`
	PlanDigest            string              `json:"plan_digest"`
	Imports               []ImportPin         `json:"imports,omitempty"`
	TypeBounds            map[string]string   `json:"type_bounds,omitempty"`
	InferredEffects       map[string]string   `json:"inferred_effects,omitempty"`
	DeclaredEffects       []string            `json:"declared_effects,omitempty"`
	BoundedLoops          []BoundedLoopInfo   `json:"bounded_loops,omitempty"`
	Ownership             []OwnershipEvent    `json:"ownership,omitempty"`
	Checkpoints           []CheckpointExplain `json:"checkpoints,omitempty"`
	Coverage              []CoverageSummary   `json:"coverage,omitempty"`
	Million8Schemas       []string            `json:"million8_schemas,omitempty"`
	Work                  WorkBoundSummary    `json:"work"`
}

// Explain computes a deterministic ExplainReport for prog without mutating prog.
func Explain(prog *Program) (*ExplainReport, error) {
	if prog == nil {
		return nil, NewDiag(ErrSyntax, Span{}, "cannot explain nil program")
	}
	res, diags := Verify(prog)
	if diags.HasErrors() {
		return res.Explain, diags.Err()
	}
	return res.Explain, nil
}

func buildExplainReport(prog *Program, state *verifyState, precomputed *VerifyResult) *ExplainReport {
	abi := prog.ABI
	if prog.EffectiveABI() == ABI2 && (abi == "" || abi == ABI) {
		abi = ABI2
	}
	var srcDigest, canonDigest, ifaceDigest, planDigest string
	if precomputed != nil {
		srcDigest = precomputed.SourceDigest
		canonDigest = precomputed.CanonicalSourceDigest
		ifaceDigest = precomputed.InterfaceDigest
		planDigest = precomputed.PlanDigest
	}
	if srcDigest == "" {
		srcDigest = ComputeSourceDigest(prog)
	}
	if canonDigest == "" {
		canonDigest = ComputeCanonicalSourceDigest(prog)
	}
	if ifaceDigest == "" {
		ifaceDigest = ComputeInterfaceDigest(prog)
	}
	if planDigest == "" {
		planDigest = computePlanDigestWithInterface(prog, ifaceDigest)
	}
	rep := &ExplainReport{
		ABI:                   abi,
		Module:                prog.Module,
		SourceDigest:          srcDigest,
		CanonicalSourceDigest: canonDigest,
		InterfaceDigest:       ifaceDigest,
		PlanDigest:            planDigest,
		TypeBounds:            make(map[string]string),
		InferredEffects:       make(map[string]string),
	}
	if len(prog.Imports) > 0 {
		rep.Imports = append([]ImportPin(nil), prog.Imports...)
		sort.Slice(rep.Imports, func(i, j int) bool { return rep.Imports[i].Module < rep.Imports[j].Module })
	}
	for _, td := range prog.Types {
		if td.Body != nil {
			rep.TypeBounds[td.Name] = td.Body.String()
		}
	}
	for _, ef := range prog.Effects {
		rep.DeclaredEffects = append(rep.DeclaredEffects, fmt.Sprintf("%s(%s->%s max_calls=%d deadline=%dms delivery=%s)",
			ef.Name, ef.RequestType.String(), ef.ResultType.String(), ef.MaxCalls, ef.DeadlineMS, ef.Delivery))
		rep.Work.MaxEffectCalls += ef.MaxCalls
	}
	sort.Strings(rep.DeclaredEffects)

	for _, fn := range prog.Functions {
		rep.InferredEffects[fn.Name] = fn.Effects.String()
	}
	if state != nil {
		rep.BoundedLoops = append(rep.BoundedLoops, state.loops...)
		rep.Ownership = append(rep.Ownership, state.ownership...)
		rep.Checkpoints = append(rep.Checkpoints, state.checkpoints...)
		rep.Coverage = append(rep.Coverage, state.coverage...)
		rep.Work.MaxSteps = state.maxSteps
		rep.Work.MaxCollectionCap = state.maxCollCap
		rep.Work.DefunctionalizedClosures = state.closures
		rep.Work.UsesFloat64 = state.usesFloat64
		rep.Work.UsesMillion8 = state.usesMillion8
	}
	if prog.UsesMillion8() {
		rep.Work.UsesMillion8 = true
		rep.Million8Schemas = prog.collectMillion8Schemas()
	}
	rep.Work.MaxActors = len(prog.Actors)
	if prog.StateMachine != nil {
		rep.Work.MaxPendingTickets = prog.StateMachine.Checkpoint.PendingTicketsBound
	}
	return rep
}
