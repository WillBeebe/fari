package bounds

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/bits"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// EvalRecursionBound computes W(0)=fallback, W(d+1)=localCost+branching*W(d),
// saturating at cap+1 (or math.MaxUint64 if cap == math.MaxUint64).
func (p *Prover) EvalRecursionBound(localCost, branching, depth, fallback, cap uint64) (uint64, bool) {
	return EvalRecursionBound(localCost, branching, depth, fallback, cap)
}

// EvalRecursionBound is the standalone form of Prover.EvalRecursionBound.
// Handles branching == 0 and branching == 1 in O(1) and breaks at fixed points,
// so even depth = math.MaxUint64 finishes in at most 65 iterations.
func EvalRecursionBound(localCost, branching, depth, fallback, cap uint64) (uint64, bool) {
	sat := uint64(math.MaxUint64)
	if cap < math.MaxUint64 {
		sat = cap + 1
	}
	if fallback > cap {
		return sat, false
	}
	if depth == 0 {
		return fallback, true
	}
	if branching == 0 {
		w := localCost
		if fallback > w {
			w = fallback
		}
		if w > cap {
			return sat, false
		}
		return w, true
	}
	if branching == 1 {
		hi, prod := bits.Mul64(depth, localCost)
		if hi != 0 {
			return sat, false
		}
		total, carry := bits.Add64(fallback, prod, 0)
		if carry != 0 || total > cap {
			return sat, false
		}
		return total, true
	}
	w := fallback
	for d := uint64(0); d < depth; d++ {
		hi, prod := bits.Mul64(branching, w)
		if hi != 0 {
			return sat, false
		}
		next, carry := bits.Add64(localCost, prod, 0)
		if carry != 0 || next > cap {
			return sat, false
		}
		if next == w {
			break
		}
		w = next
	}
	return w, true
}

// EvalHedgeBound computes nodes = 1 + keep*(depth-1) and tickets = nodes*(arms+1)
// with uint64 overflow safety.
func (p *Prover) EvalHedgeBound(arms, keep, depth, cap uint64) (uint64, uint64, bool) {
	return EvalHedgeBound(arms, keep, depth, cap)
}

// EvalHedgeBound is the standalone form of Prover.EvalHedgeBound.
func EvalHedgeBound(arms, keep, depth, cap uint64) (nodes, tickets uint64, fits bool) {
	if depth < 1 {
		return 0, 0, false
	}
	hi, prod := bits.Mul64(keep, depth-1)
	if hi != 0 {
		return math.MaxUint64, math.MaxUint64, false
	}
	nodes, carry := bits.Add64(1, prod, 0)
	if carry != 0 {
		return math.MaxUint64, math.MaxUint64, false
	}
	perNode, carry := bits.Add64(arms, 1, 0)
	if carry != 0 {
		return nodes, math.MaxUint64, false
	}
	hi, tickets = bits.Mul64(nodes, perNode)
	if hi != 0 {
		return nodes, math.MaxUint64, false
	}
	return nodes, tickets, tickets <= cap
}

// HedgeReservation is a linear opaque ticket reservation returned by PlanHedge.
// Each Split conserves remaining slots; Finish releases unused slots without
// refunding cumulative sends.
type HedgeReservation struct {
	PlanID    string
	Arms      uint64
	Keep      uint64
	Depth     uint64
	Nodes     uint64
	Tickets   uint64
	Remaining uint64
	Spent     uint64
	Finished  bool
}

// PlanHedge evaluates the hedge bound against cap and returns either a fresh
// linear HedgeReservation or an F4-BUDGET refusal diagnostic.
func PlanHedge(arms, keep, depth, cap uint64, span spec.Span) (*HedgeReservation, *spec.Diag) {
	if depth < 1 {
		return nil, spec.NewDiag(spec.ErrBudget, span, "hedge depth must be >= 1, got %d", depth)
	}
	nodes, tickets, fits := EvalHedgeBound(arms, keep, depth, cap)
	if !fits {
		return nil, spec.NewDiag(spec.ErrBudget, span,
			"hedge plan (A=%d, K=%d, D=%d) requires %d nodes and %d tickets, exceeding cap %d",
			arms, keep, depth, nodes, tickets, cap).
			WithWitness(fmt.Sprintf("nodes=%d, tickets=%d, cap=%d", nodes, tickets, cap))
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"hedge-plan|a=%d|k=%d|d=%d|cap=%d|file=%s|start=%d:%d:%d|end=%d:%d:%d",
		arms, keep, depth, cap, span.File,
		span.Start.Offset, span.Start.Line, span.Start.Col,
		span.End.Offset, span.End.Line, span.End.Col,
	)))
	id := "hedge-plan-" + hex.EncodeToString(sum[:8])
	return &HedgeReservation{
		PlanID:    id,
		Arms:      arms,
		Keep:      keep,
		Depth:     depth,
		Nodes:     nodes,
		Tickets:   tickets,
		Remaining: tickets,
	}, nil
}

// Split consumes n tickets from the reservation, returning a child slice that
// conserves total remaining slots.
func (r *HedgeReservation) Split(n uint64, span spec.Span) (*HedgeReservation, *spec.Diag) {
	if r == nil || r.Finished {
		return nil, spec.NewDiag(spec.ErrUse, span, "cannot split finished or nil hedge reservation")
	}
	if n > r.Remaining {
		return nil, spec.NewDiag(spec.ErrBudget, span, "hedge split requests %d tickets, only %d remaining", n, r.Remaining)
	}
	r.Remaining -= n
	r.Spent += n
	return &HedgeReservation{
		PlanID:    r.PlanID,
		Arms:      r.Arms,
		Keep:      r.Keep,
		Depth:     r.Depth,
		Nodes:     r.Nodes,
		Tickets:   n,
		Remaining: n,
	}, nil
}

// Finish retires the reservation and releases any unused slots without refunding Spent.
func (r *HedgeReservation) Finish() (released uint64) {
	if r == nil || r.Finished {
		return 0
	}
	released = r.Remaining
	r.Remaining = 0
	r.Finished = true
	return released
}
