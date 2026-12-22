package ir

import (
	"slices"
	"sort"
	"strings"
)

// EffectKind classifies built-in effect categories alongside user-named EffectDecls.
type EffectKind string

const (
	EffPure       EffectKind = "pure"
	EffFail       EffectKind = "fail"
	EffAwait      EffectKind = "await"
	EffClock      EffectKind = "clock"
	EffRand       EffectKind = "rand"
	EffStore      EffectKind = "store"
	EffSpawn      EffectKind = "spawn"
	EffSend       EffectKind = "send"
	EffSupervise  EffectKind = "supervise"
	EffCompensate EffectKind = "compensate"
	EffCheckpoint EffectKind = "checkpoint"
	EffPresent    EffectKind = "present"
	EffStream     EffectKind = "stream"
	EffExternal   EffectKind = "external"
)

// EffectRow is a canonical sorted, deduplicated set of declared effect names or built-in kinds.
type EffectRow []string

// NewEffectRow normalizes and deduplicates effect names.
func NewEffectRow(names ...string) EffectRow {
	if len(names) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(names))
	out := make(EffectRow, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || n == string(EffPure) || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsPure reports whether the effect row contains zero effects.
func (r EffectRow) IsPure() bool { return len(r) == 0 }

// Contains reports whether name is present in r.
func (r EffectRow) Contains(name string) bool {
	return slices.Contains(r, name)
}

// Union returns the sorted union of r and other.
func (r EffectRow) Union(other EffectRow) EffectRow {
	combined := make([]string, 0, len(r)+len(other))
	combined = append(combined, r...)
	combined = append(combined, other...)
	return NewEffectRow(combined...)
}

// SubsetOf reports whether every effect in r is allowed by other.
func (r EffectRow) SubsetOf(other EffectRow) bool {
	for _, e := range r {
		if !other.Contains(e) {
			return false
		}
	}
	return true
}

// Equal reports whether r and other contain identical effects.
func (r EffectRow) Equal(other EffectRow) bool {
	a := NewEffectRow(r...)
	b := NewEffectRow(other...)
	return slices.Equal(a, b)
}

// String renders the effect row in `{a, b}` form.
func (r EffectRow) String() string {
	norm := NewEffectRow(r...)
	return "{" + strings.Join(norm, ", ") + "}"
}

// DeliverySemantics constrains safe retry and reconciliation behavior for P2 effects.
type DeliverySemantics string

const (
	DeliveryAtMostOnce            DeliverySemantics = "at_most_once"
	DeliveryAtLeastOnceIdempotent DeliverySemantics = "at_least_once_idempotent"
	DeliveryReconcileRequired     DeliverySemantics = "reconcile_required"
)

// BackoffKind specifies retry backoff progression.
type BackoffKind string

const (
	BackoffFixed       BackoffKind = "fixed"
	BackoffLinear      BackoffKind = "linear"
	BackoffExponential BackoffKind = "exponential"
)

// RetryPolicy declares bounded retry parameters for effects and P3 Retry blocks.
type RetryPolicy struct {
	MaxAttempts      uint64      `json:"max_attempts"`
	InitialBackoffMS uint64      `json:"initial_backoff_ms,omitempty"`
	MaxBackoffMS     uint64      `json:"max_backoff_ms,omitempty"`
	Backoff          BackoffKind `json:"backoff,omitempty"`
	IdempotentOnly   bool        `json:"idempotent_only,omitempty"`
	RetryableErrors  []string    `json:"retryable_errors,omitempty"`
	Span             Span        `json:"span,omitempty"`
}

// EffectDecl declares a typed P2 host-authorized effect with bounded resource limits.
type EffectDecl struct {
	Name               string            `json:"name"`
	Kind               EffectKind        `json:"kind"`
	RequestType        *Type             `json:"request_type"`
	ResultType         *Type             `json:"result_type"`
	RequiredCapability string            `json:"required_capability"`
	MaxCalls           uint64            `json:"max_calls"`
	MaxRequestBytes    uint64            `json:"max_request_bytes"`
	MaxResultBytes     uint64            `json:"max_result_bytes"`
	DeadlineMS         uint64            `json:"deadline_ms"`
	Retry              RetryPolicy       `json:"retry"`
	Delivery           DeliverySemantics `json:"delivery"`
	CompensatingEffect string            `json:"compensating_effect,omitempty"`
	Idempotent         bool              `json:"idempotent,omitempty"`
	Span               Span              `json:"span,omitempty"`
}

// BudgetSpec sets explicit upper bounds on steps, allocations, calls, and pending tickets.
type BudgetSpec struct {
	MaxSteps          uint64            `json:"max_steps"`
	MaxAllocBytes     uint64            `json:"max_alloc_bytes,omitempty"`
	MaxCalls          uint64            `json:"max_calls,omitempty"`
	MaxOutputBytes    uint64            `json:"max_output_bytes,omitempty"`
	MaxWallTimeMS     uint64            `json:"max_wall_time_ms,omitempty"`
	MaxPendingTickets uint64            `json:"max_pending_tickets,omitempty"`
	ChargeTable       map[string]uint64 `json:"charge_table,omitempty"`
	Span              Span              `json:"span,omitempty"`
}

// VersionPins binds checkpoint restore/replay to exact program, interface, and schema identity.
type VersionPins struct {
	SourceDigest    string `json:"source_digest,omitempty"`
	InterfaceDigest string `json:"interface_digest,omitempty"`
	PlanDigest      string `json:"plan_digest,omitempty"`
	SchemaVersion   string `json:"schema_version,omitempty"`
	CompilerProfile string `json:"compiler_profile,omitempty"`
}

// ContinuationDecl represents a lowered P2 `await` resumption point with explicit serializable captures.
type ContinuationDecl struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	PendingEffect string      `json:"pending_effect"`
	ResumeParam   string      `json:"resume_param"`
	ResumeType    *Type       `json:"resume_type"`
	LiveCaptures  []FieldDecl `json:"live_captures,omitempty"`
	Body          *Expr       `json:"body,omitempty"`
	Span          Span        `json:"span,omitempty"`
}

// CheckpointSchema declares the serializable state persisted across P2 crash/restart boundaries.
type CheckpointSchema struct {
	StateType           *Type       `json:"state_type"`
	PendingTicketsBound uint64      `json:"pending_tickets_bound"`
	EventType           *Type       `json:"event_type,omitempty"`
	Counters            []FieldDecl `json:"counters,omitempty"`
	RequireExactPins    bool        `json:"require_exact_pins"`
	AllowedMigrations   []string    `json:"allowed_migrations,omitempty"`
	Span                Span        `json:"span,omitempty"`
}

// StateMachineSpec defines the lowered P2 transition machine contract:
// init(validated_input, limits) -> state; step(state, admitted_event, remaining_budget) -> transition.
type StateMachineSpec struct {
	InitFn        string             `json:"init_fn"`
	StepFn        string             `json:"step_fn"`
	InputType     *Type              `json:"input_type"`
	StateType     *Type              `json:"state_type"`
	EventType     *Type              `json:"event_type"`
	ReplyType     *Type              `json:"reply_type"`
	Budget        BudgetSpec         `json:"budget"`
	Checkpoint    CheckpointSchema   `json:"checkpoint"`
	Continuations []ContinuationDecl `json:"continuations,omitempty"`
	Span          Span               `json:"span,omitempty"`
}
