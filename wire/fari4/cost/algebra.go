// Package cost implements Package G of the Fari 4 type system:
// the (C, Delta, P, D) resource algebra, CostExpr interval evaluator,
// profile admission, Tarjan SCC causal activation graph checker,
// pure shared-node deduplication, deterministic projection runtime,
// and windowed search bounds verification.
package cost

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Compile-time interface check.
var _ spec.CostAnalyzer = (*Analyzer)(nil)

// Analyzer implements spec.CostAnalyzer.
type Analyzer struct{}

// NewAnalyzer returns a new Fari 4 cost analyzer.
func NewAnalyzer() *Analyzer {
	return &Analyzer{}
}

// Alloc returns a CostSummary representing an allocation of n units on dim:
// C = n, Delta = +n, P = n, D = 1.
func Alloc(dim string, n int64) spec.CostSummary {
	cs := spec.ZeroCost()
	if n <= 0 {
		return cs
	}
	v := big.NewInt(n)
	cs.Cumulative[dim] = new(big.Int).Set(v)
	cs.DeltaLow[dim] = new(big.Int).Set(v)
	cs.DeltaHigh[dim] = new(big.Int).Set(v)
	cs.Peak[dim] = new(big.Int).Set(v)
	cs.Depth = 1
	return cs
}

// Free returns a CostSummary representing a release of n units on dim:
// C = 0, Delta = -n, P = 0, D = 1.
func Free(dim string, n int64) spec.CostSummary {
	cs := spec.ZeroCost()
	if n <= 0 {
		return cs
	}
	neg := big.NewInt(-n)
	cs.Cumulative[dim] = big.NewInt(0)
	cs.DeltaLow[dim] = new(big.Int).Set(neg)
	cs.DeltaHigh[dim] = new(big.Int).Set(neg)
	cs.Peak[dim] = big.NewInt(0)
	cs.Depth = 1
	return cs
}

// Step returns a CostSummary representing a cumulative-only cost of n units on dim:
// C = n, Delta = 0, P = 0, D = 1.
func Step(dim string, n int64) spec.CostSummary {
	cs := spec.ZeroCost()
	if n <= 0 {
		return cs
	}
	cs.Cumulative[dim] = big.NewInt(n)
	cs.DeltaLow[dim] = big.NewInt(0)
	cs.DeltaHigh[dim] = big.NewInt(0)
	cs.Peak[dim] = big.NewInt(0)
	cs.Depth = 1
	return cs
}

func bigOrZero(m map[string]*big.Int, k string) *big.Int {
	if m == nil {
		return big.NewInt(0)
	}
	if v, ok := m[k]; ok && v != nil {
		return new(big.Int).Set(v)
	}
	return big.NewInt(0)
}

func bigMax(a, b *big.Int) *big.Int {
	if a.Cmp(b) >= 0 {
		return new(big.Int).Set(a)
	}
	return new(big.Int).Set(b)
}

func bigMin(a, b *big.Int) *big.Int {
	if a.Cmp(b) <= 0 {
		return new(big.Int).Set(a)
	}
	return new(big.Int).Set(b)
}

func bigNonNeg(a *big.Int) *big.Int {
	if a.Sign() < 0 {
		return big.NewInt(0)
	}
	return new(big.Int).Set(a)
}

func collectDims(summaries ...spec.CostSummary) []string {
	seen := make(map[string]struct{})
	for _, s := range summaries {
		for k := range s.Cumulative {
			seen[k] = struct{}{}
		}
		for k := range s.DeltaLow {
			seen[k] = struct{}{}
		}
		for k := range s.DeltaHigh {
			seen[k] = struct{}{}
		}
		for k := range s.Peak {
			seen[k] = struct{}{}
		}
	}
	dims := make([]string, 0, len(seen))
	for k := range seen {
		dims = append(dims, k)
	}
	sort.Strings(dims)
	return dims
}

func satAddUint64(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}

func satMulUint64(a, b uint64) uint64 {
	if a == 0 || b == 0 {
		return 0
	}
	if math.MaxUint64/a < b {
		return math.MaxUint64
	}
	return a * b
}

// Seq composes two sequential blocks a then b componentwise per dimension:
// C = Ca + Cb, Delta = Delta_a + Delta_b, P = max(Pa, DeltaHigh_a + Pb), D = Da + Db.
func (an *Analyzer) Seq(a, b spec.CostSummary) spec.CostSummary {
	out := spec.ZeroCost()
	for _, dim := range collectDims(a, b) {
		ca := bigOrZero(a.Cumulative, dim)
		cb := bigOrZero(b.Cumulative, dim)
		out.Cumulative[dim] = new(big.Int).Add(ca, cb)

		dla := bigOrZero(a.DeltaLow, dim)
		dlb := bigOrZero(b.DeltaLow, dim)
		out.DeltaLow[dim] = new(big.Int).Add(dla, dlb)

		dha := bigOrZero(a.DeltaHigh, dim)
		dhb := bigOrZero(b.DeltaHigh, dim)
		out.DeltaHigh[dim] = new(big.Int).Add(dha, dhb)

		pa := bigOrZero(a.Peak, dim)
		pb := bigOrZero(b.Peak, dim)
		peakB := new(big.Int).Add(dha, pb)
		out.Peak[dim] = bigNonNeg(bigMax(pa, peakB))
	}
	out.Depth = satAddUint64(a.Depth, b.Depth)
	return out
}

// Branch joins two exclusive branches from a common entry componentwise:
// C = max(Ca, Cb), P = max(Pa, Pb), D = max(Da, Db),
// DeltaLow = min(DeltaLow_a, DeltaLow_b), DeltaHigh = max(DeltaHigh_a, DeltaHigh_b).
func (an *Analyzer) Branch(a, b spec.CostSummary) spec.CostSummary {
	out := spec.ZeroCost()
	for _, dim := range collectDims(a, b) {
		out.Cumulative[dim] = bigMax(bigOrZero(a.Cumulative, dim), bigOrZero(b.Cumulative, dim))
		out.DeltaLow[dim] = bigMin(bigOrZero(a.DeltaLow, dim), bigOrZero(b.DeltaLow, dim))
		out.DeltaHigh[dim] = bigMax(bigOrZero(a.DeltaHigh, dim), bigOrZero(b.DeltaHigh, dim))
		out.Peak[dim] = bigNonNeg(bigMax(bigOrZero(a.Peak, dim), bigOrZero(b.Peak, dim)))
	}
	if a.Depth >= b.Depth {
		out.Depth = a.Depth
	} else {
		out.Depth = b.Depth
	}
	return out
}

// Parallel composes two independent parallel children componentwise:
// C = Ca + Cb, P = Pa + Pb, Delta = Delta_a + Delta_b, D = max(Da, Db) + spawnJoinDepth.
func (an *Analyzer) Parallel(a, b spec.CostSummary, spawnJoinDepth uint64) spec.CostSummary {
	out := spec.ZeroCost()
	for _, dim := range collectDims(a, b) {
		out.Cumulative[dim] = new(big.Int).Add(bigOrZero(a.Cumulative, dim), bigOrZero(b.Cumulative, dim))
		out.DeltaLow[dim] = new(big.Int).Add(bigOrZero(a.DeltaLow, dim), bigOrZero(b.DeltaLow, dim))
		out.DeltaHigh[dim] = new(big.Int).Add(bigOrZero(a.DeltaHigh, dim), bigOrZero(b.DeltaHigh, dim))
		out.Peak[dim] = bigNonNeg(new(big.Int).Add(bigOrZero(a.Peak, dim), bigOrZero(b.Peak, dim)))
	}
	maxD := a.Depth
	if b.Depth > maxD {
		maxD = b.Depth
	}
	out.Depth = satAddUint64(maxD, spawnJoinDepth)
	return out
}

// Loop summarizes an exact loop of count identical iterations:
// If count == 0, all coordinates are zero.
// Otherwise: C = n*C_body, Delta = n*Delta_body,
// P = P_body + max(0, (n-1)*DeltaHigh_body), D = n*D_body.
func (an *Analyzer) Loop(body spec.CostSummary, count uint64) spec.CostSummary {
	if count == 0 {
		return spec.ZeroCost()
	}
	out := spec.ZeroCost()
	n := new(big.Int).SetUint64(count)
	nMinus1 := new(big.Int).SetUint64(count - 1)
	for _, dim := range collectDims(body) {
		out.Cumulative[dim] = new(big.Int).Mul(n, bigOrZero(body.Cumulative, dim))
		out.DeltaLow[dim] = new(big.Int).Mul(n, bigOrZero(body.DeltaLow, dim))
		dh := bigOrZero(body.DeltaHigh, dim)
		out.DeltaHigh[dim] = new(big.Int).Mul(n, dh)

		extra := new(big.Int).Mul(nMinus1, dh)
		if extra.Sign() < 0 {
			extra.SetInt64(0)
		}
		p := bigOrZero(body.Peak, dim)
		out.Peak[dim] = bigNonNeg(new(big.Int).Add(p, extra))
	}
	out.Depth = satMulUint64(count, body.Depth)
	return out
}

// Interval represents a conservative nonnegative integer interval [Low, High]
// saturated at cap+1.
type Interval struct {
	Low  *big.Int
	High *big.Int
}

// PointInterval constructs an exact [v, v] interval.
func PointInterval(v uint64) Interval {
	return Interval{
		Low:  new(big.Int).SetUint64(v),
		High: new(big.Int).SetUint64(v),
	}
}

// RangeInterval constructs [lo, hi].
func RangeInterval(lo, hi uint64) Interval {
	if hi < lo {
		hi = lo
	}
	return Interval{
		Low:  new(big.Int).SetUint64(lo),
		High: new(big.Int).SetUint64(hi),
	}
}

func nonNegBig(v *big.Int) *big.Int {
	if v == nil || v.Sign() < 0 {
		return big.NewInt(0)
	}
	return new(big.Int).Set(v)
}

func satBig(v, sat *big.Int) *big.Int {
	if v == nil || v.Sign() < 0 {
		return big.NewInt(0)
	}
	if v.Cmp(sat) > 0 {
		return new(big.Int).Set(sat)
	}
	return new(big.Int).Set(v)
}

const maxSumUnroll uint64 = 65536

// exactInterval tracks a nonnegative interval [low, high] where unboundedHigh
// represents +infinity. When evaluating with a bound B >= 1, low is clamped to
// min(low, B) (sound under-approximation) and any finite high > B is promoted
// to unboundedHigh = true (sound over-approximation).
type exactInterval struct {
	low           *big.Int
	high          *big.Int
	unboundedHigh bool
}

func (iv exactInterval) isZero() bool {
	return !iv.unboundedHigh && iv.high.Sign() == 0
}

func (iv exactInterval) clamp(bound *big.Int) exactInterval {
	lo := nonNegBig(iv.low)
	if lo.Cmp(bound) > 0 {
		lo = new(big.Int).Set(bound)
	}
	if iv.unboundedHigh {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	hi := nonNegBig(iv.high)
	if hi.Cmp(lo) < 0 {
		hi = new(big.Int).Set(lo)
	}
	if hi.Cmp(bound) > 0 {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	return exactInterval{low: lo, high: hi}
}

func addExact(a, b exactInterval, bound *big.Int) exactInterval {
	lo := new(big.Int).Add(a.low, b.low)
	if lo.Cmp(bound) > 0 {
		lo = new(big.Int).Set(bound)
	}
	if a.unboundedHigh || b.unboundedHigh {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	hi := new(big.Int).Add(a.high, b.high)
	if hi.Cmp(bound) > 0 {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	return exactInterval{low: lo, high: hi}
}

func mulExact(a, b exactInterval, bound *big.Int) exactInterval {
	lo := new(big.Int).Mul(a.low, b.low)
	if lo.Cmp(bound) > 0 {
		lo = new(big.Int).Set(bound)
	}
	// For every finite nonnegative integer n, 0 * n == 0.
	if a.isZero() || b.isZero() {
		return exactInterval{low: big.NewInt(0), high: big.NewInt(0)}
	}
	if a.unboundedHigh || b.unboundedHigh {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	hi := new(big.Int).Mul(a.high, b.high)
	if hi.Cmp(bound) > 0 {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	return exactInterval{low: lo, high: hi}
}

func maxExact(a, b exactInterval, bound *big.Int) exactInterval {
	lo := bigMax(a.low, b.low)
	if lo.Cmp(bound) > 0 {
		lo = new(big.Int).Set(bound)
	}
	if a.unboundedHigh || b.unboundedHigh {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	hi := bigMax(a.high, b.high)
	if hi.Cmp(bound) > 0 {
		return exactInterval{low: lo, unboundedHigh: true}
	}
	return exactInterval{low: lo, high: hi}
}

// EvalCostExpr evaluates a symbolic CostExpr with conservative interval arithmetic
// on closed nonnegative limits, saturating all returned values at cap+1.
// Summation limits are evaluated without premature saturation at cap+1 so that
// terms that are zero for small indices cannot hide later positive terms.
func EvalCostExpr(expr spec.CostExpr, env map[string]Interval, cap uint64) Interval {
	sat := new(big.Int).SetUint64(cap)
	sat.Add(sat, big.NewInt(1))

	// Preserve caller variable ranges without pre-clamping to sat so they remain
	// accurate when referenced inside CostSum.Limit.
	exactEnv := make(map[string]exactInterval, len(env))
	for k, iv := range env {
		lo := nonNegBig(iv.Low)
		hi := nonNegBig(iv.High)
		if hi.Cmp(lo) < 0 {
			hi = new(big.Int).Set(lo)
		}
		exactEnv[k] = exactInterval{low: lo, high: hi}
	}

	res := evalCostExprExact(expr, exactEnv, sat)
	lo := satBig(res.low, sat)
	if res.unboundedHigh {
		return Interval{Low: lo, High: new(big.Int).Set(sat)}
	}
	return Interval{Low: lo, High: satBig(res.high, sat)}
}

func evalCostExprExact(expr spec.CostExpr, env map[string]exactInterval, bound *big.Int) exactInterval {
	switch expr.Tag {
	case spec.CostConst:
		v := nonNegBig(expr.Const)
		return (exactInterval{low: v, high: new(big.Int).Set(v)}).clamp(bound)

	case spec.CostVar:
		if iv, ok := env[expr.Var]; ok {
			return iv.clamp(bound)
		}
		// Unknown variable: conservative [0, +inf).
		return exactInterval{low: big.NewInt(0), unboundedHigh: true}

	case spec.CostAdd:
		acc := exactInterval{low: big.NewInt(0), high: big.NewInt(0)}
		for _, ch := range expr.Children {
			acc = addExact(acc, evalCostExprExact(ch, env, bound), bound)
		}
		return acc

	case spec.CostMul:
		acc := exactInterval{low: big.NewInt(1), high: big.NewInt(1)}
		for _, ch := range expr.Children {
			acc = mulExact(acc, evalCostExprExact(ch, env, bound), bound)
		}
		return acc.clamp(bound)

	case spec.CostMax:
		if len(expr.Children) == 0 {
			return exactInterval{low: big.NewInt(0), high: big.NewInt(0)}
		}
		acc := evalCostExprExact(expr.Children[0], env, bound)
		for _, ch := range expr.Children[1:] {
			acc = maxExact(acc, evalCostExprExact(ch, env, bound), bound)
		}
		return acc

	case spec.CostSum:
		// Finite summation over BoundVar in [0, Limit-1].
		if expr.Limit == nil || len(expr.Children) == 0 {
			return exactInterval{low: big.NewInt(0), high: big.NewInt(0)}
		}
		// Do not prematurely saturate Limit at bound when bound <= maxSumUnroll;
		// ensure we can distinguish every exact limit up to maxSumUnroll from > maxSumUnroll.
		limitBound := new(big.Int).SetUint64(maxSumUnroll + 1)
		if bound.Cmp(limitBound) > 0 {
			limitBound = new(big.Int).Set(bound)
		}
		lim := evalCostExprExact(*expr.Limit, env, limitBound)

		subEnv := make(map[string]exactInterval, len(env)+1)
		for k, v := range env {
			subEnv[k] = v
		}

		// Exact unrolling when the upper limit is finite and <= maxSumUnroll.
		if !lim.unboundedHigh && lim.high.IsUint64() && lim.high.Uint64() <= maxSumUnroll {
			loCount := lim.low.Uint64()
			hiCount := lim.high.Uint64()
			loSum := big.NewInt(0)
			hiSum := big.NewInt(0)
			hiUnbounded := false
			for i := uint64(0); i < hiCount; i++ {
				idx := new(big.Int).SetUint64(i)
				subEnv[expr.BoundVar] = exactInterval{low: idx, high: new(big.Int).Set(idx)}
				bodyIv := evalCostExprExact(expr.Children[0], subEnv, bound)
				if i < loCount && loSum.Cmp(bound) < 0 {
					loSum.Add(loSum, bodyIv.low)
					if loSum.Cmp(bound) > 0 {
						loSum = new(big.Int).Set(bound)
					}
				}
				if !hiUnbounded {
					if bodyIv.unboundedHigh {
						hiUnbounded = true
					} else {
						hiSum.Add(hiSum, bodyIv.high)
						if hiSum.Cmp(bound) > 0 {
							hiUnbounded = true
						}
					}
				}
				hiAtBound := hiUnbounded || hiSum.Cmp(bound) >= 0
				if hiAtBound && (loSum.Cmp(bound) >= 0 || i+1 >= loCount) {
					if i+1 < hiCount {
						hiUnbounded = true
					}
					break
				}
			}
			return exactInterval{low: loSum, high: hiSum, unboundedHigh: hiUnbounded}.clamp(bound)
		}

		// Large or unbounded upper limit:
		// 1. Accumulate a sound lower bound by unrolling up to min(lim.low, maxSumUnroll),
		//    then applying a conservative lower bound over [maxSumUnroll, lim.low-1].
		loSum := big.NewInt(0)
		unrollLo := maxSumUnroll
		if lim.low.IsUint64() && lim.low.Uint64() < unrollLo {
			unrollLo = lim.low.Uint64()
		}
		for i := uint64(0); i < unrollLo && loSum.Cmp(bound) < 0; i++ {
			idx := new(big.Int).SetUint64(i)
			subEnv[expr.BoundVar] = exactInterval{low: idx, high: new(big.Int).Set(idx)}
			bodyIv := evalCostExprExact(expr.Children[0], subEnv, bound)
			loSum.Add(loSum, bodyIv.low)
			if loSum.Cmp(bound) > 0 {
				loSum = new(big.Int).Set(bound)
			}
		}
		maxUnrollBig := new(big.Int).SetUint64(maxSumUnroll)
		if loSum.Cmp(bound) < 0 && lim.low.Cmp(maxUnrollBig) > 0 {
			rem := new(big.Int).Sub(lim.low, maxUnrollBig)
			maxLoIdx := new(big.Int).Sub(lim.low, big.NewInt(1))
			subEnv[expr.BoundVar] = exactInterval{low: maxUnrollBig, high: maxLoIdx}
			remBody := evalCostExprExact(expr.Children[0], subEnv, bound)
			loSum.Add(loSum, new(big.Int).Mul(rem, remBody.low))
			if loSum.Cmp(bound) > 0 {
				loSum = new(big.Int).Set(bound)
			}
		}

		// 2. Compute a sound upper bound by evaluating the body over the full index range.
		if lim.unboundedHigh {
			subEnv[expr.BoundVar] = exactInterval{low: big.NewInt(0), unboundedHigh: true}
		} else {
			maxIdx := new(big.Int).Sub(lim.high, big.NewInt(1))
			if maxIdx.Sign() < 0 {
				maxIdx.SetInt64(0)
			}
			subEnv[expr.BoundVar] = exactInterval{low: big.NewInt(0), high: maxIdx}
		}
		bodyIv := evalCostExprExact(expr.Children[0], subEnv, bound)
		hiTotal := mulExact(lim, bodyIv, bound)
		return exactInterval{low: loSum, high: hiTotal.high, unboundedHigh: hiTotal.unboundedHigh}.clamp(bound)

	default:
		return exactInterval{low: big.NewInt(0), unboundedHigh: true}
	}
}

// CheckAdmission validates cs against prof, returning F4-BUDGET naming the
// dominating dimension if any configured profile ceiling is exceeded.
func (an *Analyzer) CheckAdmission(cs spec.CostSummary, prof spec.Profile, span spec.Span) *spec.Diag {
	type check struct {
		dim    string
		kind   string
		actual *big.Int
		limit  uint64
	}
	var checks []check
	if prof.MaxExpandedSteps > 0 {
		checks = append(checks, check{"steps", "cumulative", bigOrZero(cs.Cumulative, "steps"), prof.MaxExpandedSteps})
	}
	if prof.MaxPeakAllocBytes > 0 {
		checks = append(checks, check{"alloc_bytes", "peak", bigOrZero(cs.Peak, "alloc_bytes"), prof.MaxPeakAllocBytes})
		checks = append(checks, check{"bytes", "peak", bigOrZero(cs.Peak, "bytes"), prof.MaxPeakAllocBytes})
	}
	if prof.MaxTotalAllocBytes > 0 {
		checks = append(checks, check{"alloc_bytes", "cumulative", bigOrZero(cs.Cumulative, "alloc_bytes"), prof.MaxTotalAllocBytes})
		checks = append(checks, check{"bytes", "cumulative", bigOrZero(cs.Cumulative, "bytes"), prof.MaxTotalAllocBytes})
	}
	if prof.MaxMountedOccurrences > 0 {
		mounted := bigMax(bigOrZero(cs.Peak, "mounted"), bigOrZero(cs.Cumulative, "mounted"))
		checks = append(checks, check{"mounted", "occurrences", mounted, prof.MaxMountedOccurrences})
	}
	if prof.Wire.Tickets > 0 {
		checks = append(checks, check{"tickets", "cumulative", bigOrZero(cs.Cumulative, "tickets"), uint64(prof.Wire.Tickets)})
	}
	if prof.Wire.Actors > 0 {
		actors := bigMax(bigOrZero(cs.Peak, "actors"), bigOrZero(cs.Cumulative, "actors"))
		checks = append(checks, check{"actors", "live", actors, uint64(prof.Wire.Actors)})
	}
	if prof.Wire.MailboxDepth > 0 {
		for _, dim := range collectDims(cs) {
			if strings.HasPrefix(dim, "queue:") {
				checks = append(checks, check{dim, "peak", bigOrZero(cs.Peak, dim), uint64(prof.Wire.MailboxDepth)})
			}
		}
	}

	var best *check
	var bestLimit *big.Int
	for i := range checks {
		c := &checks[i]
		lim := new(big.Int).SetUint64(c.limit)
		if c.actual.Cmp(lim) <= 0 {
			continue
		}
		if best == nil {
			best = c
			bestLimit = lim
			continue
		}
		// Pick the violated check maximizing actual / limit via exact cross-multiplication;
		// preserve deterministic slice order on ties.
		lhs := new(big.Int).Mul(c.actual, bestLimit)
		rhs := new(big.Int).Mul(best.actual, lim)
		if lhs.Cmp(rhs) > 0 {
			best = c
			bestLimit = lim
		}
	}
	if best != nil {
		return spec.NewDiag(
			spec.ErrBudget,
			span,
			"resource budget exceeded on dimension %s (%s): %s > %d",
			best.dim, best.kind, best.actual.String(), best.limit,
		).WithConstraint(fmt.Sprintf("%s.%s <= %d", best.dim, best.kind, best.limit)).
			WithWitness(fmt.Sprintf("%s=%s", best.dim, best.actual.String()))
	}
	return nil
}

// CheckMounted verifies total mounted occurrences (windows * rowsPerWindow)
// against prof.MaxMountedOccurrences, returning F4-BUDGET if exceeded.
func (an *Analyzer) CheckMounted(windows, rowsPerWindow uint64, prof spec.Profile, span spec.Span) (uint64, *spec.Diag) {
	total := satMulUint64(windows, rowsPerWindow)
	if prof.MaxMountedOccurrences > 0 && total > prof.MaxMountedOccurrences {
		return total, spec.NewDiag(
			spec.ErrBudget,
			span,
			"mounted occurrences exceeded: %d (%d windows * %d rows) > cap %d",
			total, windows, rowsPerWindow, prof.MaxMountedOccurrences,
		).WithConstraint(fmt.Sprintf("mounted <= %d", prof.MaxMountedOccurrences)).
			WithWitness(fmt.Sprintf("mounted=%d", total))
	}
	return total, nil
}

// CheckWindowedSearch verifies that a windowed byte-substring search covers
// all bytes and phrases up to maxPhraseBytes without gaps or missed boundary matches:
// strideBytes > 0, windowBytes >= maxPhraseBytes,
// overlapBytes >= maxPhraseBytes - 1 (when maxPhraseBytes > 0),
// overlapBytes < windowBytes, and strideBytes <= windowBytes - overlapBytes.
// Returns F4-BOUND otherwise.
func (an *Analyzer) CheckWindowedSearch(windowBytes, overlapBytes, strideBytes, maxPhraseBytes uint64, span spec.Span) *spec.Diag {
	if strideBytes == 0 {
		return spec.NewDiag(
			spec.ErrBound,
			span,
			"windowed search requires strictly positive stride (got 0)",
		).WithConstraint("strideBytes > 0").
			WithWitness("strideBytes=0")
	}
	if windowBytes < maxPhraseBytes {
		return spec.NewDiag(
			spec.ErrBound,
			span,
			"windowed search window size %d is smaller than max phrase length %d",
			windowBytes, maxPhraseBytes,
		).WithConstraint(fmt.Sprintf("windowBytes >= %d", maxPhraseBytes)).
			WithWitness(fmt.Sprintf("windowBytes=%d", windowBytes))
	}
	if maxPhraseBytes > 0 && overlapBytes < maxPhraseBytes-1 {
		return spec.NewDiag(
			spec.ErrBound,
			span,
			"windowed search overlap %d is smaller than required %d (maxPhraseBytes - 1)",
			overlapBytes, maxPhraseBytes-1,
		).WithConstraint(fmt.Sprintf("overlapBytes >= %d", maxPhraseBytes-1)).
			WithWitness(fmt.Sprintf("overlapBytes=%d", overlapBytes))
	}
	if overlapBytes >= windowBytes {
		return spec.NewDiag(
			spec.ErrBound,
			span,
			"windowed search overlap %d must be strictly smaller than window size %d",
			overlapBytes, windowBytes,
		).WithConstraint(fmt.Sprintf("overlapBytes < %d", windowBytes)).
			WithWitness(fmt.Sprintf("overlapBytes=%d", overlapBytes))
	}
	maxStride := windowBytes - overlapBytes
	if strideBytes > maxStride {
		return spec.NewDiag(
			spec.ErrBound,
			span,
			"windowed search stride %d exceeds maximum %d (windowBytes - overlapBytes)",
			strideBytes, maxStride,
		).WithConstraint(fmt.Sprintf("strideBytes <= %d", maxStride)).
			WithWitness(fmt.Sprintf("strideBytes=%d", strideBytes))
	}
	return nil
}
