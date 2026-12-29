package eval

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// ErrCode classifies deterministic runtime and boundary failures in the reference evaluator.
type ErrCode string

const (
	ErrInvalidProgram      ErrCode = "E-INVALID-PROGRAM"
	ErrInvalidInput        ErrCode = "E-INVALID-INPUT"
	ErrInvalidOutput       ErrCode = "E-INVALID-OUTPUT"
	ErrBoundsViolation     ErrCode = "E-BOUNDS"
	ErrBudgetExceeded      ErrCode = "E-BUDGET"
	ErrWorkExceeded        ErrCode = "E-WORK"
	ErrCallDepthExceeded   ErrCode = "E-CALL-DEPTH"
	ErrMemoryExceeded      ErrCode = "E-MEMORY"
	ErrOutputBytesExceeded ErrCode = "E-OUTPUT-BYTES"
	ErrOverflow            ErrCode = "E-OVERFLOW"
	ErrDivByZero           ErrCode = "E-DIV-BY-ZERO"
	ErrShiftOutOfRange     ErrCode = "E-SHIFT-RANGE"
	ErrFloatPolicy         ErrCode = "E-FLOAT-POLICY"
	ErrInvalidUTF8         ErrCode = "E-INVALID-UTF8"
	ErrRegexBound          ErrCode = "E-REGEX-BOUND"
	ErrJsonInvalid         ErrCode = "E-JSON-INVALID"
	ErrLinearViolation     ErrCode = "E-LINEAR-USE"
	ErrMatchFailed         ErrCode = "E-MATCH-FAILED"
	ErrScope               ErrCode = "E-SCOPE"
	ErrTypeMismatch        ErrCode = "E-TYPE"

	// P2 Effects, Checkpoints, Replay & Failure Windows.
	ErrEffectUnauthorized  ErrCode = "E-EFFECT-UNAUTH"
	ErrEffectLimitExceeded ErrCode = "E-EFFECT-LIMIT"
	ErrPinMismatch         ErrCode = "E-PIN-MISMATCH"
	ErrDuplicateTicket     ErrCode = "E-DUPLICATE-TICKET"
	ErrStaleEpoch          ErrCode = "E-STALE-EPOCH"
	ErrCancelledTicket     ErrCode = "E-CANCELLED-TICKET"
	ErrDeliveryUncertain   ErrCode = "E-DELIVERY-UNCERTAIN"
	ErrTicketNotFound      ErrCode = "E-TICKET-NOT-FOUND"
	ErrCheckpointInvalid   ErrCode = "E-CHECKPOINT-INVALID"
	ErrReplayMismatch      ErrCode = "E-REPLAY-MISMATCH"

	// P3 Actors, Supervision & Orchestration.
	ErrActorNotFound       ErrCode = "E-ACTOR-NOT-FOUND"
	ErrActorLimitExceeded  ErrCode = "E-ACTOR-LIMIT"
	ErrActorBackpressure   ErrCode = "E-ACTOR-BACKPRESSURE"
	ErrSupervisorExhausted ErrCode = "E-SUPERVISOR-EXHAUSTED"
	ErrQuorumFailed        ErrCode = "E-QUORUM-FAILED"
	ErrRaceFailed          ErrCode = "E-RACE-FAILED"
	ErrSelectEmpty         ErrCode = "E-SELECT-EMPTY"
	ErrDeadlineExceeded    ErrCode = "E-DEADLINE-EXCEEDED"
	ErrRetryExhausted      ErrCode = "E-RETRY-EXHAUSTED"
	ErrCancelled           ErrCode = "E-CANCELLED"
)

// EvalError is a deterministic, span-annotated runtime error produced by the reference evaluator.
type EvalError struct {
	Code    ErrCode     `json:"code"`
	Message string      `json:"message"`
	Span    ir.Span     `json:"span,omitempty"`
	Diags   ir.DiagList `json:"diags,omitempty"`
	Detail  string      `json:"detail,omitempty"`
	// StepLimitExceeded distinguishes aggregate evaluator exhaustion from
	// local bounds (e.g. a fold), which can also report E-BUDGET.
	StepLimitExceeded bool `json:"step_limit_exceeded,omitempty"`
}

// Error implements the error interface.
func (e *EvalError) Error() string {
	if e == nil {
		return ""
	}
	if !e.Span.IsZero() {
		if e.Detail != "" {
			return fmt.Sprintf("%s (%s): %s [%s]", e.Code, e.Span, e.Message, e.Detail)
		}
		return fmt.Sprintf("%s (%s): %s", e.Code, e.Span, e.Message)
	}
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s [%s]", e.Code, e.Message, e.Detail)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func newErr(code ErrCode, sp ir.Span, format string, args ...any) *EvalError {
	return &EvalError{
		Code:    code,
		Message: fmt.Sprintf(format, args...),
		Span:    sp,
	}
}

func (e *EvalError) withDetail(detail string) *EvalError {
	if e != nil {
		e.Detail = detail
	}
	return e
}

// ErrCodeOf extracts the EvalError code when err is an *EvalError.
func ErrCodeOf(err error) (ErrCode, bool) {
	if err == nil {
		return "", false
	}
	if ee, ok := err.(*EvalError); ok && ee != nil {
		return ee.Code, true
	}
	return "", false
}

// Limits configures runtime resource budgets enforced during evaluation and state-machine steps.
type Limits struct {
	MaxSteps          uint64            `json:"max_steps"`
	MaxAllocBytes     uint64            `json:"max_alloc_bytes"`
	MaxCallDepth      int               `json:"max_call_depth"`
	MaxCalls          uint64            `json:"max_calls"`
	MaxOutputBytes    uint64            `json:"max_output_bytes"`
	MaxPendingTickets uint64            `json:"max_pending_tickets"`
	MaxActors         int               `json:"max_actors"`
	ChargeTable       map[string]uint64 `json:"charge_table,omitempty"`
}

// DefaultLimits returns conservative runtime limits aligned with ir.DefaultProfile().
func DefaultLimits() Limits {
	p := ir.DefaultProfile()
	return Limits{
		MaxSteps:          p.MaxLoopSteps,
		MaxAllocBytes:     p.MaxAllocBytes,
		MaxCallDepth:      p.MaxCallDepth,
		MaxCalls:          1024,
		MaxOutputBytes:    p.MaxAllocBytes,
		MaxPendingTickets: uint64(p.MaxPendingTickets),
		MaxActors:         p.MaxActors,
	}
}

// LimitsFromProfile derives runtime Limits from an ir.Profile and optional ir.BudgetSpec.
// Explicit non-zero ceilings in budget tighten or define the effective ceilings without
// exceeding the profile's hard limits.
func LimitsFromProfile(p ir.Profile, budget *ir.BudgetSpec) Limits {
	lim := Limits{
		MaxSteps:          p.MaxLoopSteps,
		MaxAllocBytes:     p.MaxAllocBytes,
		MaxCallDepth:      p.MaxCallDepth,
		MaxCalls:          1024,
		MaxOutputBytes:    p.MaxAllocBytes,
		MaxPendingTickets: uint64(p.MaxPendingTickets),
		MaxActors:         p.MaxActors,
	}
	if lim.MaxSteps == 0 {
		lim.MaxSteps = ir.DefaultMaxLoopSteps
	}
	if lim.MaxAllocBytes == 0 {
		lim.MaxAllocBytes = ir.DefaultMaxAllocBytes
	}
	if lim.MaxCallDepth == 0 {
		lim.MaxCallDepth = ir.DefaultMaxCallDepth
	}
	if lim.MaxOutputBytes == 0 {
		lim.MaxOutputBytes = lim.MaxAllocBytes
	}
	if lim.MaxPendingTickets == 0 {
		lim.MaxPendingTickets = uint64(ir.DefaultMaxPendingTickets)
	}
	if lim.MaxActors == 0 {
		lim.MaxActors = ir.DefaultMaxActors
	}
	if budget != nil {
		if budget.MaxSteps > 0 && budget.MaxSteps < lim.MaxSteps {
			lim.MaxSteps = budget.MaxSteps
		}
		if budget.MaxAllocBytes > 0 && budget.MaxAllocBytes < lim.MaxAllocBytes {
			lim.MaxAllocBytes = budget.MaxAllocBytes
		}
		if budget.MaxCalls > 0 {
			lim.MaxCalls = budget.MaxCalls
		}
		if budget.MaxOutputBytes > 0 && budget.MaxOutputBytes < lim.MaxOutputBytes {
			lim.MaxOutputBytes = budget.MaxOutputBytes
		}
		if budget.MaxPendingTickets > 0 && budget.MaxPendingTickets < lim.MaxPendingTickets {
			lim.MaxPendingTickets = budget.MaxPendingTickets
		}
		if len(budget.ChargeTable) > 0 {
			lim.ChargeTable = make(map[string]uint64, len(budget.ChargeTable))
			for k, v := range budget.ChargeTable {
				lim.ChargeTable[k] = v
			}
		}
	}
	return lim
}

// MergeLimits merges non-zero budget overrides onto base by taking the stricter
// (minimum) ceiling for each resource limit while retaining omitted (zero) fields
// from base. Overrides never raise limits above base's hard ceilings.
func MergeLimits(base Limits, override *Limits) Limits {
	out := base
	if len(base.ChargeTable) > 0 {
		out.ChargeTable = make(map[string]uint64, len(base.ChargeTable))
		for k, v := range base.ChargeTable {
			out.ChargeTable[k] = v
		}
	}
	if override == nil {
		return out
	}
	if override.MaxSteps > 0 && (out.MaxSteps == 0 || override.MaxSteps < out.MaxSteps) {
		out.MaxSteps = override.MaxSteps
	}
	if override.MaxAllocBytes > 0 && (out.MaxAllocBytes == 0 || override.MaxAllocBytes < out.MaxAllocBytes) {
		out.MaxAllocBytes = override.MaxAllocBytes
	}
	if override.MaxCallDepth > 0 && (out.MaxCallDepth == 0 || override.MaxCallDepth < out.MaxCallDepth) {
		out.MaxCallDepth = override.MaxCallDepth
	}
	if override.MaxCalls > 0 && (out.MaxCalls == 0 || override.MaxCalls < out.MaxCalls) {
		out.MaxCalls = override.MaxCalls
	}
	if override.MaxOutputBytes > 0 && (out.MaxOutputBytes == 0 || override.MaxOutputBytes < out.MaxOutputBytes) {
		out.MaxOutputBytes = override.MaxOutputBytes
	}
	if override.MaxPendingTickets > 0 && (out.MaxPendingTickets == 0 || override.MaxPendingTickets < out.MaxPendingTickets) {
		out.MaxPendingTickets = override.MaxPendingTickets
	}
	if override.MaxActors > 0 && (out.MaxActors == 0 || override.MaxActors < out.MaxActors) {
		out.MaxActors = override.MaxActors
	}
	if len(override.ChargeTable) > 0 {
		if out.ChargeTable == nil {
			out.ChargeTable = make(map[string]uint64, len(override.ChargeTable))
		}
		for k, v := range override.ChargeTable {
			if cur, ok := out.ChargeTable[k]; !ok || v > cur {
				out.ChargeTable[k] = v
			}
		}
	}
	return out
}

// Usage reports deterministic resource consumption charged during evaluation or a transition.
type Usage struct {
	Steps          uint64 `json:"steps"`
	LoopIterations uint64 `json:"loop_iterations"`
	AllocBytes     uint64 `json:"alloc_bytes"`
	PeakCallDepth  int    `json:"peak_call_depth"`
	EffectCalls    uint64 `json:"effect_calls"`
	OutputBytes    uint64 `json:"output_bytes"`
}

// Add accumulates delta into u.
func (u *Usage) Add(delta Usage) {
	u.Steps += delta.Steps
	u.LoopIterations += delta.LoopIterations
	u.AllocBytes += delta.AllocBytes
	if delta.PeakCallDepth > u.PeakCallDepth {
		u.PeakCallDepth = delta.PeakCallDepth
	}
	u.EffectCalls += delta.EffectCalls
	u.OutputBytes += delta.OutputBytes
}

type budgetTracker struct {
	limits    Limits
	usage     Usage
	callDepth int
	workStack []workFrame
}

type workFrame struct {
	fnName    string
	startStep uint64
	maxWork   uint64
}

func newBudgetTracker(lim Limits) *budgetTracker {
	return &budgetTracker{limits: lim}
}

func (b *budgetTracker) chargeCost(op string, defaultCost uint64) uint64 {
	if b != nil && b.limits.ChargeTable != nil {
		if c, ok := b.limits.ChargeTable[op]; ok && c > 0 {
			return c
		}
	}
	return defaultCost
}

func (b *budgetTracker) chargeSteps(op string, n uint64, sp ir.Span) error {
	if b == nil {
		return nil
	}
	cost := n
	if op != "" && n == 1 {
		cost = b.chargeCost(op, 1)
	}
	if b.limits.MaxSteps > 0 && (cost > b.limits.MaxSteps || b.usage.Steps > b.limits.MaxSteps-cost) {
		err := newErr(ErrBudgetExceeded, sp, "step budget exceeded: used %d + %d > max %d", b.usage.Steps, cost, b.limits.MaxSteps)
		err.StepLimitExceeded = true
		return err
	}
	b.usage.Steps += cost
	// Enforce active function MaxWork ceilings.
	for i := range b.workStack {
		wf := &b.workStack[i]
		if wf.maxWork > 0 && b.usage.Steps-wf.startStep > wf.maxWork {
			return newErr(ErrWorkExceeded, sp, "function %q exceeded MaxWork %d (used %d)", wf.fnName, wf.maxWork, b.usage.Steps-wf.startStep)
		}
	}
	return nil
}

func (b *budgetTracker) chargeLoopIter(sp ir.Span) error {
	if b == nil {
		return nil
	}
	b.usage.LoopIterations++
	return b.chargeSteps("loop_iter", 1, sp)
}

func (b *budgetTracker) chargeAlloc(bytes uint64, sp ir.Span) error {
	if b == nil || bytes == 0 {
		return nil
	}
	if b.limits.MaxAllocBytes > 0 && (bytes > b.limits.MaxAllocBytes || b.usage.AllocBytes > b.limits.MaxAllocBytes-bytes) {
		return newErr(ErrMemoryExceeded, sp, "allocation budget exceeded: used %d + %d > max %d bytes", b.usage.AllocBytes, bytes, b.limits.MaxAllocBytes)
	}
	b.usage.AllocBytes += bytes
	return nil
}

func (b *budgetTracker) chargeOutput(bytes uint64, sp ir.Span) error {
	if b == nil || bytes == 0 {
		return nil
	}
	if b.limits.MaxOutputBytes > 0 && (bytes > b.limits.MaxOutputBytes || b.usage.OutputBytes > b.limits.MaxOutputBytes-bytes) {
		return newErr(ErrOutputBytesExceeded, sp, "output byte budget exceeded: used %d + %d > max %d bytes", b.usage.OutputBytes, bytes, b.limits.MaxOutputBytes)
	}
	b.usage.OutputBytes += bytes
	return nil
}

func (b *budgetTracker) chargeEffectCall(sp ir.Span) error {
	if b == nil {
		return nil
	}
	if b.limits.MaxCalls > 0 && b.usage.EffectCalls >= b.limits.MaxCalls {
		return newErr(ErrEffectLimitExceeded, sp, "effect call budget exceeded: max %d calls", b.limits.MaxCalls)
	}
	b.usage.EffectCalls++
	return nil
}

func (b *budgetTracker) enterCall(fnName string, maxWork uint64, sp ir.Span) error {
	if b == nil {
		return nil
	}
	b.callDepth++
	if b.callDepth > b.usage.PeakCallDepth {
		b.usage.PeakCallDepth = b.callDepth
	}
	if b.limits.MaxCallDepth > 0 && b.callDepth > b.limits.MaxCallDepth {
		b.callDepth--
		return newErr(ErrCallDepthExceeded, sp, "call depth %d exceeds limit %d entering %q", b.callDepth+1, b.limits.MaxCallDepth, fnName)
	}
	b.workStack = append(b.workStack, workFrame{
		fnName:    fnName,
		startStep: b.usage.Steps,
		maxWork:   maxWork,
	})
	return nil
}

func (b *budgetTracker) leaveCall() {
	if b == nil {
		return
	}
	if b.callDepth > 0 {
		b.callDepth--
	}
	if len(b.workStack) > 0 {
		b.workStack = b.workStack[:len(b.workStack)-1]
	}
}
