package uses

import (
	"fmt"
	"math"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// CheckEffect verifies that required effect is admitted by the declared effect row (F4-EFFECT).
func (c *Checker) CheckEffect(required spec.Effect, declared spec.EffectRow, span spec.Span) *spec.Diag {
	if declared.Contains(required) {
		return nil
	}
	return spec.NewDiag(spec.ErrEffect, span,
		"effect %s is not admitted by declared effect row %s", required, declared).
		WithExpectedInferred(declared.String(), required.String())
}

// CheckEffectRow verifies that every effect in required is admitted by declared (F4-EFFECT).
func (c *Checker) CheckEffectRow(required, declared spec.EffectRow, span spec.Span) *spec.Diag {
	if required.SubrowOf(declared) {
		return nil
	}
	return spec.NewDiag(spec.ErrEffect, span,
		"effect row %s is not admitted by declared effect row %s", required, declared).
		WithExpectedInferred(declared.String(), required.String())
}

// CheckAuthority verifies that an effectful operation holds a valid permit of the
// required kind and matching scope (F4-AUTH: T04-06, T08-11).
func (c *Checker) CheckAuthority(op, requiredPermitKind string, scope spec.ScopeID, permit *spec.TPermit, span spec.Span) *spec.Diag {
	if permit == nil {
		return spec.NewDiag(spec.ErrAuth, span,
			"operation %q requires %s permit, but none was provided", op, requiredPermitKind).
			WithExpectedInferred(requiredPermitKind, "none")
	}
	if requiredPermitKind != "" && permit.Kind != requiredPermitKind {
		return spec.NewDiag(spec.ErrAuth, span,
			"operation %q requires %s permit, got %s", op, requiredPermitKind, permit.Kind).
			WithExpectedInferred(requiredPermitKind, permit.Kind)
	}
	if scope != "" && permit.Scope != scope {
		return spec.NewDiag(spec.ErrAuth, span,
			"operation %q requires %s for scope %q, got scope %q",
			op, requiredPermitKind, scope, permit.Scope).
			WithOrigin(string(scope)).
			WithExpectedInferred(string(scope), string(permit.Scope))
	}
	return nil
}

// CheckFlow checks whether valueLabel under pc may flow to sinkAudience:
// sinkAudience ⊆ valueLabel ∩ pc (F4-FLOW: T04-07..T04-11).
func (c *Checker) CheckFlow(valueLabel, pc, sinkAudience spec.Label, span spec.Span, reason string) *spec.Diag {
	effective := valueLabel.Meet(pc)
	if effective.FlowsTo(sinkAudience) {
		return nil
	}
	msg := fmt.Sprintf("information flow violation: effective label %s (value %s ∩ pc %s) cannot flow to audience %s",
		effective, valueLabel, pc, sinkAudience)
	if reason != "" {
		msg = fmt.Sprintf("%s (%s)", msg, reason)
	}
	return spec.NewDiag(spec.ErrFlow, span, "%s", msg).
		WithExpectedInferred(sinkAudience.String(), effective.String())
}

// CheckClosureCall verifies that invoking fn under callPC satisfies the closure's
// latent sink policy (T04-08: secret-selected closure with public sink fails F4-FLOW).
func (c *Checker) CheckClosureCall(fn *spec.TFn, callPC spec.Label, span spec.Span) *spec.Diag {
	if fn == nil || !fn.Control.HasLatentSink {
		return nil
	}
	return c.CheckFlow(fn.Control.CaptureLabel, callPC, fn.Control.RequiredSink, span,
		"closure invocation latent sink")
}

// TaintLabel computes the output label of a pure operation (e.g. length, digest, equality)
// over operands under control label pc (T04-09, T04-10).
func TaintLabel(pc spec.Label, operands ...spec.Label) spec.Label {
	out := pc
	for _, op := range operands {
		out = out.Meet(op)
	}
	return out
}

// Release is the sole trusted declassification primitive. It validates the ReleasePermit,
// destination audience policy, and optional valueOrigin before atomically consuming both,
// leaving ctx untouched on any error.
func (c *Checker) Release(ctx *Context, valueOrigin, permitOrigin spec.OriginID, dstAudience spec.Label, span spec.Span) (spec.Label, *spec.Diag) {
	if ctx == nil {
		return spec.NoReadersLabel(), spec.NewDiag(spec.ErrUse, span, "nil context in release")
	}
	permitEntry, ok := ctx.Delta[permitOrigin]
	if !ok {
		return spec.NoReadersLabel(), spec.NewDiag(spec.ErrUse, span, "unknown resource origin %q", permitOrigin).
			WithOrigin(string(permitOrigin))
	}
	if permitEntry.Consumed {
		d := spec.NewDiag(spec.ErrUse, span, "resource origin %q already consumed", permitOrigin).
			WithOrigin(string(permitOrigin))
		if !permitEntry.ConsumedAt.IsZero() {
			d.WithRelated(permitEntry.ConsumedAt, "previously consumed here")
		}
		return spec.NoReadersLabel(), d
	}
	innerPermit, permitLbl := unwrapTypeLabel(permitEntry.Type)
	permit, ok := innerPermit.(*spec.TPermit)
	if !ok || permit.Kind != "ReleasePermit" {
		return spec.NoReadersLabel(), spec.NewDiag(spec.ErrAuth, span,
			"release requires a ReleasePermit, got %s", permitEntry.Type).
			WithOrigin(string(permitOrigin))
	}
	if !permit.Audience.FlowsTo(dstAudience) {
		return spec.NoReadersLabel(), spec.NewDiag(spec.ErrFlow, span,
			"ReleasePermit audience %s does not authorize release to %s",
			permit.Audience, dstAudience).
			WithOrigin(string(permitOrigin)).
			WithExpectedInferred(permit.Audience.String(), dstAudience.String())
	}
	effPC := ctx.PC.Meet(permitLbl)
	if !effPC.FlowsTo(dstAudience) {
		return spec.NoReadersLabel(), spec.NewDiag(spec.ErrFlow, span,
			"release under control label %s cannot declassify to %s",
			effPC, dstAudience).
			WithOrigin(string(permitOrigin)).
			WithExpectedInferred(dstAudience.String(), effPC.String())
	}

	var valEntry spec.ResourceEntry
	if valueOrigin != "" {
		if valueOrigin == permitOrigin {
			return spec.NoReadersLabel(), spec.NewDiag(spec.ErrUse, span,
				"release value origin %q cannot be the same as permit origin", valueOrigin).
				WithOrigin(string(valueOrigin))
		}
		var exists bool
		valEntry, exists = ctx.Delta[valueOrigin]
		if !exists {
			return spec.NoReadersLabel(), spec.NewDiag(spec.ErrUse, span,
				"unknown value origin %q in release", valueOrigin).
				WithOrigin(string(valueOrigin))
		}
		if valEntry.Consumed {
			d := spec.NewDiag(spec.ErrUse, span,
				"value origin %q already consumed", valueOrigin).
				WithOrigin(string(valueOrigin))
			if !valEntry.ConsumedAt.IsZero() {
				d.WithRelated(valEntry.ConsumedAt, "previously consumed here")
			}
			return spec.NoReadersLabel(), d
		}
		if ContainsCredentialWith(valEntry.Type, c.NominalResolver) {
			return spec.NoReadersLabel(), spec.NewDiag(spec.ErrFlow, span,
				"release cannot declassify opaque Credential or custody secret in type %s", valEntry.Type).
				WithOrigin(string(valueOrigin))
		}
	}

	// All preconditions verified; commit mutations atomically.
	permitEntry.Consumed = true
	permitEntry.ConsumedAt = span
	permitEntry.ConsumedMsg = "spent by release primitive"
	ctx.Delta[permitOrigin] = permitEntry
	if valueOrigin != "" {
		valEntry.Consumed = true
		valEntry.ConsumedAt = span
		valEntry.ConsumedMsg = "consumed by release primitive"
		ctx.Delta[valueOrigin] = valEntry
	}
	return dstAudience, nil
}

// CredentialOp classifies forbidden operations on opaque TCredential values.
type CredentialOp string

const (
	CredOpPrint         CredentialOp = "print"
	CredOpSerialize     CredentialOp = "serialize"
	CredOpEquality      CredentialOp = "equality"
	CredOpEscapeClosure CredentialOp = "escaping_closure"
)

// CheckCredentialUse rejects opaque credentials from printing, serialization,
// equality inspection, or embedding in escaping closures (F4-FLOW).
func (c *Checker) CheckCredentialUse(t spec.Type, op CredentialOp, span spec.Span) *spec.Diag {
	if !ContainsCredentialWith(t, c.NominalResolver) {
		return nil
	}
	return spec.NewDiag(spec.ErrFlow, span,
		"opaque Credential in type %s cannot be used in %s", t, op)
}

// ContainsCredential reports whether t is or contains a *spec.TCredential.
func ContainsCredential(t spec.Type) bool {
	return ContainsCredentialWith(t, nil)
}

// ContainsCredentialWith reports whether t is or contains a *spec.TCredential or custody secret,
// optionally expanding nominal definitions via resolve (including zero-arg nominal wrappers).
func ContainsCredentialWith(t spec.Type, resolve func(*spec.TNominal) []spec.Type) bool {
	return containsCredentialVisited(t, resolve, map[string]bool{})
}

// ContainsCustodySecretWith reports whether t is or contains a private custody secret,
// optionally expanding nominal definitions via resolve.
func ContainsCustodySecretWith(t spec.Type, resolve func(*spec.TNominal) []spec.Type) bool {
	return containsCustodySecretVisited(t, resolve, map[string]bool{})
}

func containsCustodySecretVisited(t spec.Type, resolve func(*spec.TNominal) []spec.Type, visited map[string]bool) bool {
	t = spec.Deref(t)
	if t == nil {
		return false
	}
	if spec.IsCustodySecretType(t) {
		return true
	}
	switch x := t.(type) {
	case *spec.TLabeled:
		return containsCustodySecretVisited(x.Inner, resolve, visited)
	case *spec.TSeq:
		return containsCustodySecretVisited(x.Elem, resolve, visited)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if containsCustodySecretVisited(e, resolve, visited) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		for _, f := range x.Fields {
			if containsCustodySecretVisited(f.Type, resolve, visited) {
				return true
			}
		}
		return false
	case *spec.TOption:
		return containsCustodySecretVisited(x.Elem, resolve, visited)
	case *spec.TResult:
		return containsCustodySecretVisited(x.Ok, resolve, visited) || containsCustodySecretVisited(x.Err, resolve, visited)
	case *spec.TNominal:
		for _, a := range x.Args {
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				if containsCustodySecretVisited(a.Type, resolve, visited) {
					return true
				}
			case spec.KindRow:
				if a.Row != nil && containsCustodySecretVisited(a.Row, resolve, visited) {
					return true
				}
			}
		}
		if resolve != nil {
			visitKey := x.ID.String() + "|" + x.String()
			if visited[visitKey] {
				return false
			}
			visited[visitKey] = true
			defer delete(visited, visitKey)
			for _, subTy := range resolve(x) {
				if containsCustodySecretVisited(subTy, resolve, visited) {
					return true
				}
			}
		}
		return false
	case *spec.TFn:
		for _, p := range x.Params {
			if containsCustodySecretVisited(p, resolve, visited) {
				return true
			}
		}
		return containsCustodySecretVisited(x.Ret, resolve, visited)
	case *spec.TExists:
		for _, w := range x.Where {
			if containsCustodySecretVisited(w.TypeArg, resolve, visited) {
				return true
			}
		}
		return containsCustodySecretVisited(x.Body, resolve, visited)
	case *spec.TIndex:
		return containsCustodySecretVisited(x.Key, resolve, visited) || containsCustodySecretVisited(x.Value, resolve, visited)
	case *spec.TSet:
		return containsCustodySecretVisited(x.Key, resolve, visited)
	case *spec.TTree:
		return containsCustodySecretVisited(x.Elem, resolve, visited)
	case *spec.TTicket:
		return containsCustodySecretVisited(x.Payload, resolve, visited)
	case *spec.TRound:
		return containsCustodySecretVisited(x.Payload, resolve, visited)
	case *spec.TReply:
		return containsCustodySecretVisited(x.Payload, resolve, visited)
	case *spec.TSnapshot:
		return containsCustodySecretVisited(x.Elem, resolve, visited)
	case *spec.TPatch:
		return containsCustodySecretVisited(x.Elem, resolve, visited)
	case *spec.TEvent:
		return containsCustodySecretVisited(x.Elem, resolve, visited)
	case *spec.TCodec:
		return containsCustodySecretVisited(x.Elem, resolve, visited) || containsCustodySecretVisited(x.Alphabet, resolve, visited)
	case *spec.TPreserved:
		return containsCustodySecretVisited(x.Elem, resolve, visited)
	default:
		return false
	}
}

func containsCredentialVisited(t spec.Type, resolve func(*spec.TNominal) []spec.Type, visited map[string]bool) bool {
	t = spec.Deref(t)
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *spec.TCredential:
		return true
	case *spec.TLabeled:
		return containsCredentialVisited(x.Inner, resolve, visited)
	case *spec.TSeq:
		return containsCredentialVisited(x.Elem, resolve, visited)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if containsCredentialVisited(e, resolve, visited) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		for _, f := range x.Fields {
			if containsCredentialVisited(f.Type, resolve, visited) {
				return true
			}
		}
		return false
	case *spec.TOption:
		return containsCredentialVisited(x.Elem, resolve, visited)
	case *spec.TResult:
		return containsCredentialVisited(x.Ok, resolve, visited) || containsCredentialVisited(x.Err, resolve, visited)
	case *spec.TNominal:
		if spec.IsCustodySecretType(x) {
			return true
		}
		for _, a := range x.Args {
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				if containsCredentialVisited(a.Type, resolve, visited) {
					return true
				}
			case spec.KindRow:
				if a.Row != nil && containsCredentialVisited(a.Row, resolve, visited) {
					return true
				}
			}
		}
		if resolve != nil {
			visitKey := x.ID.String() + "|" + x.String()
			if visited[visitKey] {
				return false
			}
			visited[visitKey] = true
			defer delete(visited, visitKey)
			for _, subTy := range resolve(x) {
				if containsCredentialVisited(subTy, resolve, visited) {
					return true
				}
			}
		}
		return false
	case *spec.TFn:
		for _, p := range x.Params {
			if containsCredentialVisited(p, resolve, visited) {
				return true
			}
		}
		return containsCredentialVisited(x.Ret, resolve, visited)
	case *spec.TExists:
		for _, w := range x.Where {
			if containsCredentialVisited(w.TypeArg, resolve, visited) {
				return true
			}
		}
		return containsCredentialVisited(x.Body, resolve, visited)
	case *spec.TIndex:
		return containsCredentialVisited(x.Key, resolve, visited) || containsCredentialVisited(x.Value, resolve, visited)
	case *spec.TSet:
		return containsCredentialVisited(x.Key, resolve, visited)
	case *spec.TTree:
		return containsCredentialVisited(x.Elem, resolve, visited)
	case *spec.TTicket:
		return containsCredentialVisited(x.Payload, resolve, visited)
	case *spec.TRound:
		return containsCredentialVisited(x.Payload, resolve, visited)
	case *spec.TReply:
		return containsCredentialVisited(x.Payload, resolve, visited)
	case *spec.TSnapshot:
		return containsCredentialVisited(x.Elem, resolve, visited)
	case *spec.TPatch:
		return containsCredentialVisited(x.Elem, resolve, visited)
	case *spec.TEvent:
		return containsCredentialVisited(x.Elem, resolve, visited)
	case *spec.TCodec:
		return containsCredentialVisited(x.Elem, resolve, visited) || containsCredentialVisited(x.Alphabet, resolve, visited)
	case *spec.TPreserved:
		return containsCredentialVisited(x.Elem, resolve, visited)
	default:
		return false
	}
}

// RetrySpec describes an `encore N` retry block's resource admissibility.
type RetrySpec struct {
	MaxRetries        uint64 // N in `encore N` (permits at most N+1 attempts)
	EntryResources    []spec.OriginID
	RestoredResources map[spec.OriginID]bool
	AttemptAllowances uint64 // fresh attempt allowances issued in advance
	UncertainDelivery bool   // true if a prior attempt ended in unknown(Retired)
}

func hasRetryAllowances(allowances, maxRetries uint64) bool {
	return maxRetries < math.MaxUint64 && allowances >= maxRetries+1
}

func formatNeededAttempts(maxRetries uint64) string {
	if maxRetries == math.MaxUint64 {
		return "2^64"
	}
	return fmt.Sprintf("%d", maxRetries+1)
}

// CheckRetry verifies `encore N` admissibility: entry resources must be restored for
// each retried path, or a finite tuple of N+1 fresh attempt allowances must be issued
// in advance. Rejects retrying uncertain delivery with spent permission (F4-RETRY, T04-12).
func (c *Checker) CheckRetry(req RetrySpec, span spec.Span) *spec.Diag {
	hasFresh := hasRetryAllowances(req.AttemptAllowances, req.MaxRetries)
	if req.UncertainDelivery && !hasFresh {
		return spec.NewDiag(spec.ErrRetry, span,
			"cannot retry after uncertain delivery (unknown/Retired) without fresh attempt allowances (need %s, have %d)",
			formatNeededAttempts(req.MaxRetries), req.AttemptAllowances)
	}
	for _, id := range req.EntryResources {
		if !req.RestoredResources[id] && !hasFresh {
			return spec.NewDiag(spec.ErrRetry, span,
				"encore %d cannot retry: entry resource %q is not restored and only %d/%s fresh allowances exist",
				req.MaxRetries, id, req.AttemptAllowances, formatNeededAttempts(req.MaxRetries)).
				WithOrigin(string(id))
		}
	}
	return nil
}

// SubmitOutcome models the three post-states of submit(request, permission):
// accepted(Ticket) | refused(Unsent) | unknown(Retired).
type SubmitOutcome uint8

const (
	SubmitAccepted SubmitOutcome = iota
	SubmitRefused
	SubmitUnknown
)

// SubmitResult describes the post-state produced by ApplySubmit.
type SubmitResult struct {
	Outcome           SubmitOutcome
	TicketOrigin      spec.OriginID // populated on SubmitAccepted
	PermitRestored    bool          // true only on SubmitRefused
	UncertainDelivery bool          // true only on SubmitUnknown
}

// ApplySubmit transitions a send permission according to the submit post-state model.
// - SubmitAccepted: consumes permit (if non-reusable), binds a new linear TTicket.
// - SubmitRefused: returns the original unspent permit (not consumed).
// - SubmitUnknown: consumes permit (if non-reusable) and retires the attempt (UncertainDelivery=true).
func (c *Checker) ApplySubmit(ctx *Context, permitName string, outcome SubmitOutcome, ticketType *spec.TTicket, span spec.Span) (SubmitResult, *spec.Diag) {
	if outcome != SubmitRefused && outcome != SubmitAccepted && outcome != SubmitUnknown {
		return SubmitResult{}, spec.NewDiag(spec.ErrUse, span, "invalid submit outcome %d", outcome)
	}

	var requiredScope spec.ScopeID
	if ticketType != nil {
		requiredScope = ticketType.Mesh
	}

	// Reusable SendPermit in Gamma.
	if rb, ok := ctx.Gamma[permitName]; ok {
		inner, _ := unwrapTypeLabel(rb.Type)
		p, ok := inner.(*spec.TPermit)
		if !ok {
			p = nil
		}
		if d := c.CheckAuthority("submit", "SendPermit", requiredScope, p, span); d != nil {
			return SubmitResult{}, d
		}
		return applySubmitOutcome(ctx, outcome, ticketType, span), nil
	}

	// Affine/linear SendPermit in Delta.
	origin, ok := ctx.Bindings[permitName]
	if !ok {
		return SubmitResult{}, spec.NewDiag(spec.ErrUse, span, "unknown send permit %q", permitName)
	}
	entry, exists := ctx.Delta[origin]
	if !exists {
		return SubmitResult{}, spec.NewDiag(spec.ErrUse, span, "missing origin %q for send permit %q", origin, permitName).
			WithOrigin(string(origin))
	}
	if entry.Consumed {
		d := spec.NewDiag(spec.ErrUse, span, "send permit %q already consumed", permitName).
			WithOrigin(string(origin))
		if !entry.ConsumedAt.IsZero() {
			d.WithRelated(entry.ConsumedAt, "previously consumed here")
		}
		return SubmitResult{}, d
	}
	if entry.Type != nil {
		inner, _ := unwrapTypeLabel(entry.Type)
		p, ok := inner.(*spec.TPermit)
		if !ok {
			p = nil
		}
		if d := c.CheckAuthority("submit", "SendPermit", requiredScope, p, span); d != nil {
			return SubmitResult{}, d
		}
	}

	if outcome != SubmitRefused {
		entry.Consumed = true
		entry.ConsumedAt = span
		entry.ConsumedMsg = fmt.Sprintf("moved via %q", permitName)
		ctx.Delta[origin] = entry
	}
	return applySubmitOutcome(ctx, outcome, ticketType, span), nil
}

func applySubmitOutcome(ctx *Context, outcome SubmitOutcome, ticketType *spec.TTicket, span spec.Span) SubmitResult {
	switch outcome {
	case SubmitRefused:
		return SubmitResult{Outcome: SubmitRefused, PermitRestored: true}
	case SubmitAccepted:
		if ticketType == nil {
			ticketType = &spec.TTicket{ID: "ticket"}
		}
		tid := ctx.Bind("", ticketType, ticketType.Mesh, "pending", span)
		return SubmitResult{Outcome: SubmitAccepted, TicketOrigin: tid}
	default:
		return SubmitResult{Outcome: SubmitUnknown, UncertainDelivery: true}
	}
}

// AwaitOutcome models the four post-states of await(ticket):
// replied(VerifiedReply) | timed_out | cancelled | failed(Fault).
type AwaitOutcome uint8

const (
	AwaitReplied AwaitOutcome = iota
	AwaitTimedOut
	AwaitCancelled
	AwaitFailed
)

// ApplyAwait consumes the pending linear ticket across all four await outcomes.
// Timeouts never authorize retransmission.
func (c *Checker) ApplyAwait(ctx *Context, ticketOrigin spec.OriginID, outcome AwaitOutcome, span spec.Span) *spec.Diag {
	reason := fmt.Sprintf("consumed by await (outcome=%d)", outcome)
	_, d := ctx.ConsumeOrigin(ticketOrigin, span, reason)
	return d
}
