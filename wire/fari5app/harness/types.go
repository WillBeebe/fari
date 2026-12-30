package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// ReproSchemaVersion identifies the portable minimized reproducer format.
const ReproSchemaVersion = "fari.repro/1"

// GoldenSchemaVersion identifies the golden replay trace format.
const GoldenSchemaVersion = "fari.golden/1"

// TargetKind identifies an execution backend for differential testing and standalone runners.
type TargetKind string

const (
	TargetEval   TargetKind = "eval"
	TargetGo     TargetKind = "go"
	TargetPython TargetKind = "python"
	TargetJS     TargetKind = "js"
	TargetOTP    TargetKind = "otp"

	// TargetWasm compiles only part of the language, so it is not among
	// AllSupportedTargets. RunDifferentialCall and RunDifferentialBatch take it.
	TargetWasm TargetKind = "wasm"
)

// IsKnownTarget reports whether t is a recognized P7 harness target.
func IsKnownTarget(t TargetKind) bool {
	return w5IsKnownTarget(t)
}

// AllSupportedTargets returns all built-in P7 harness targets in canonical order.
func AllSupportedTargets() []TargetKind {
	return []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetOTP}
}

// NormalizeTargets deduplicates targets in deterministic caller order while preserving
// unknown target names so callers fail closed explicitly rather than dropping them.
func NormalizeTargets(targets []TargetKind) []TargetKind {
	if len(targets) == 0 {
		return nil
	}
	seen := make(map[TargetKind]bool, len(targets))
	out := make([]TargetKind, 0, len(targets))
	for _, t := range targets {
		if seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func hasNonEvalTargets(targets []TargetKind) bool {
	for _, t := range targets {
		if t != TargetEval {
			return true
		}
	}
	return false
}

// OutcomeStatus classifies how a target execution concluded, strictly separating
// genuine Fari runtime traps from unsupported targets and toolchain/compile errors.
type OutcomeStatus string

const (
	OutcomeOK          OutcomeStatus = "ok"
	OutcomeTrap        OutcomeStatus = "trap"
	OutcomeUnsupported OutcomeStatus = "unsupported"
	OutcomeInfraError  OutcomeStatus = "infra_error"
)

// VirtualClock provides a deterministic, monotonic virtual millisecond clock
// for P7 scenario/property/actor execution with zero wall-clock dependencies.
type VirtualClock struct {
	InitialMS int64   `json:"initial_ms"`
	CurrentMS int64   `json:"current_ms"`
	Ticks     []int64 `json:"ticks,omitempty"`
}

// NewVirtualClock creates a VirtualClock initialized at initialMS.
func NewVirtualClock(initialMS int64) *VirtualClock {
	return &VirtualClock{
		InitialMS: initialMS,
		CurrentMS: initialMS,
		Ticks:     []int64{initialMS},
	}
}

// NowMS returns the current virtual timestamp in milliseconds.
func (c *VirtualClock) NowMS() int64 {
	if c == nil {
		return 0
	}
	return c.CurrentMS
}

// AdvanceTo moves the virtual clock monotonically forward to tsMS.
func (c *VirtualClock) AdvanceTo(tsMS int64) int64 {
	if c == nil {
		return tsMS
	}
	nextMS, ticked := w5AdvanceClockTo(c.CurrentMS, tsMS)
	if ticked {
		c.CurrentMS = nextMS
		c.Ticks = append(c.Ticks, c.CurrentMS)
	}
	return c.CurrentMS
}

// AdvanceBy advances the virtual clock monotonically by deltaMS if deltaMS > 0.
func (c *VirtualClock) AdvanceBy(deltaMS int64) int64 {
	if c == nil {
		return 0
	}
	nextMS, ticked := w5AdvanceClockBy(c.CurrentMS, deltaMS)
	if ticked {
		c.CurrentMS = nextMS
		c.Ticks = append(c.Ticks, c.CurrentMS)
	}
	return c.CurrentMS
}

// Clone returns a deep copy of the VirtualClock.
func (c *VirtualClock) Clone() *VirtualClock {
	if c == nil {
		return nil
	}
	return &VirtualClock{
		InitialMS: c.InitialMS,
		CurrentMS: c.CurrentMS,
		Ticks:     append([]int64(nil), c.Ticks...),
	}
}

// NamedInput pairs a declared parameter or quantifier name with its concrete eval.Value.
type NamedInput struct {
	Name  string     `json:"name"`
	Value eval.Value `json:"value"`
	// Type is the declared type, which a value alone cannot show: an empty Seq
	// does not say what it holds, and text does not say how long it may be.
	Type *ir.Type `json:"-"`
}

// ReproEvent represents one minimized event in a PortableRepro.
type ReproEvent struct {
	StepIndex  int                    `json:"step_index"`
	Seq        uint64                 `json:"seq"`
	AtMS       uint64                 `json:"at_ms"`
	Kind       string                 `json:"kind"`
	Payload    *eval.Value            `json:"payload,omitempty"`
	PayloadStr string                 `json:"payload_summary,omitempty"`
	TicketID   string                 `json:"ticket_id,omitempty"`
	Epoch      uint64                 `json:"epoch,omitempty"`
	Fault      *ir.FaultInjectionSpec `json:"fault,omitempty"`
	Span       ir.Span                `json:"span,omitempty"`
}

// TargetOutcome records the canonical execution result of a single target runtime.
type TargetOutcome struct {
	Target            TargetKind    `json:"target"`
	Status            OutcomeStatus `json:"status,omitempty"`
	TrapCode          string        `json:"trap_code,omitempty"`
	Passed            bool          `json:"passed"`
	ValueJSON         string        `json:"value_json,omitempty"`
	CanonicalDigest   string        `json:"canonical_digest,omitempty"`
	TraceDigest       string        `json:"trace_digest,omitempty"`
	CheckpointDigest  string        `json:"checkpoint_digest,omitempty"`
	TransitionDigests []string      `json:"transition_digests,omitempty"`
	ElapsedVirtualMS  int64         `json:"elapsed_virtual_ms,omitempty"`
	ExitCode          int           `json:"exit_code"`
	Error             string        `json:"error,omitempty"`
}

// PortableRepro captures a deterministic, delta-debugged minimal reproducer
// identifying the first divergent event/step and exact IR source span.
type PortableRepro struct {
	Schema             string                  `json:"schema"`
	Kind               string                  `json:"kind"` // "scenario", "property", "differential", "replay", "mutation"
	Module             string                  `json:"module"`
	Name               string                  `json:"name"`
	EntryFn            string                  `json:"entry_fn,omitempty"`
	Seed               uint64                  `json:"seed"`
	InterfaceDigest    string                  `json:"interface_digest,omitempty"`
	PlanDigest         string                  `json:"plan_digest,omitempty"`
	SourceDigest       string                  `json:"source_digest,omitempty"`
	Inputs             []NamedInput            `json:"inputs,omitempty"`
	Events             []ReproEvent            `json:"events,omitempty"`
	Faults             []ir.FaultInjectionSpec `json:"faults,omitempty"`
	FirstDivergentStep int                     `json:"first_divergent_step"`
	FirstDivergentSeq  uint64                  `json:"first_divergent_seq,omitempty"`
	DivergentField     string                  `json:"divergent_field,omitempty"`
	WantSummary        string                  `json:"want_summary,omitempty"`
	GotSummary         string                  `json:"got_summary,omitempty"`
	Span               ir.Span                 `json:"span,omitempty"`
	TargetOutcomes     []TargetOutcome         `json:"target_outcomes,omitempty"`
	ShrinkSteps        int                     `json:"shrink_steps"`
	OriginalLen        int                     `json:"original_len"`
	MinimizedLen       int                     `json:"minimized_len"`
	Reason             string                  `json:"reason,omitempty"`
}

// MarshalCanonical serializes the PortableRepro cleanly as formatted JSON.
func (r *PortableRepro) MarshalCanonical() ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("nil PortableRepro")
	}
	if r.Schema == "" {
		r.Schema = ReproSchemaVersion
	}
	return json.MarshalIndent(r, "", "  ")
}

// Digest returns a deterministic SHA-256 hex digest of the PortableRepro.
func (r *PortableRepro) Digest() string {
	raw, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// AppliedFault logs one fault injection action applied at virtual time/step.
type AppliedFault struct {
	AtStep     int          `json:"at_step"`
	FaultKind  ir.FaultKind `json:"fault_kind"`
	TicketID   string       `json:"ticket_id,omitempty"`
	DelayMS    uint64       `json:"delay_ms,omitempty"`
	VirtualMS  int64        `json:"virtual_ms"`
	EffectDesc string       `json:"effect_desc"`
	Span       ir.Span      `json:"span,omitempty"`
}

// GoldenStep summarizes one deterministic state-machine or function transition for golden comparison.
type GoldenStep struct {
	StepIndex       int            `json:"step_index"`
	EventSeq        uint64         `json:"event_seq"`
	EventKind       eval.EventKind `json:"event_kind"`
	ClockMS         int64          `json:"clock_ms"`
	Epoch           uint64         `json:"epoch"`
	Accepted        bool           `json:"accepted"`
	StateDigest     string         `json:"state_digest"`
	ReplySummary    string         `json:"reply_summary"`
	RejectionCode   eval.ErrCode   `json:"rejection_code,omitempty"`
	RejectionReason string         `json:"rejection_reason,omitempty"`
	PendingCount    int            `json:"pending_count"`
	CheckpointHash  string         `json:"checkpoint_hash"`
	Span            ir.Span        `json:"span,omitempty"`
}

// GoldenTrace stores a canonical offline replay golden snapshot.
type GoldenTrace struct {
	Schema                string         `json:"schema"`
	Module                string         `json:"module"`
	Scenario              string         `json:"scenario"`
	VersionPins           ir.VersionPins `json:"version_pins"`
	InitialCheckpointHash string         `json:"initial_checkpoint_hash"`
	FinalCheckpointHash   string         `json:"final_checkpoint_hash"`
	TraceDigest           string         `json:"trace_digest"`
	Steps                 []GoldenStep   `json:"steps"`
	Digest                string         `json:"digest"`
}

// RunOptions configures scenario, property, and differential harness runs.
type RunOptions struct {
	Limits         *eval.Limits
	Capabilities   map[string]bool
	Targets        []TargetKind
	Seed           uint64
	ShrinkMaxSteps int
	ClockMS        int64
	ToolTimeout    time.Duration
	PythonBin      string
	GJSBin         string
	ErlBin         string
	ErlcBin        string
	GoldenTrace    *GoldenTrace
	// InitialMachineInput supplies the InitFn input value for P2 state-machine scenarios.
	InitialMachineInput *eval.Value
	// InitialFuncArgs supplies initial positional arguments for functional scenario calls.
	InitialFuncArgs []eval.Value
}

// ScenarioResult reports the full outcome of executing one P7 ScenarioSpec.
type ScenarioResult struct {
	Scenario       string            `json:"scenario"`
	Passed         bool              `json:"passed"`
	VirtualClock   *VirtualClock     `json:"virtual_clock,omitempty"`
	AppliedFaults  []AppliedFault    `json:"applied_faults,omitempty"`
	EvalValue      *eval.Value       `json:"eval_value,omitempty"`
	ReplayTrace    *eval.ReplayTrace `json:"replay_trace,omitempty"`
	GoldenTrace    *GoldenTrace      `json:"golden_trace,omitempty"`
	TargetOutcomes []TargetOutcome   `json:"target_outcomes,omitempty"`
	Assertions     []AssertionResult `json:"assertions,omitempty"`
	Repro          *PortableRepro    `json:"repro,omitempty"`
	Error          string            `json:"error,omitempty"`
}

// AssertionResult records one evaluated ScenarioAssertion outcome.
type AssertionResult struct {
	Name      string  `json:"name"`
	Passed    bool    `json:"passed"`
	EvalError bool    `json:"eval_error,omitempty"`
	Message   string  `json:"message,omitempty"`
	Span      ir.Span `json:"span,omitempty"`
}

// PropertyResult reports the full outcome of executing one P7 PropertySpec.
type PropertyResult struct {
	Property       string          `json:"property"`
	Passed         bool            `json:"passed"`
	Seed           uint64          `json:"seed"`
	CasesRun       int             `json:"cases_run"`
	CasesSkipped   int             `json:"cases_skipped"`
	VirtualClock   *VirtualClock   `json:"virtual_clock,omitempty"`
	TargetOutcomes []TargetOutcome `json:"target_outcomes,omitempty"`
	Repro          *PortableRepro  `json:"repro,omitempty"`
	Error          string          `json:"error,omitempty"`
}
