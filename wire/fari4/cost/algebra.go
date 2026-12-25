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
	"sync"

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
	if n <= 0 {
		return spec.CostSummary{}
	}
	return spec.CostSummary{
		Cumulative: map[string]*big.Int{dim: big.NewInt(n)},
		DeltaLow:   map[string]*big.Int{dim: big.NewInt(n)},
		DeltaHigh:  map[string]*big.Int{dim: big.NewInt(n)},
		Peak:       map[string]*big.Int{dim: big.NewInt(n)},
		Depth:      1,
	}
}

// Free returns a CostSummary representing a release of n units on dim:
// C = 0, Delta = -n, P = 0, D = 1.
func Free(dim string, n int64) spec.CostSummary {
	if n <= 0 {
		return spec.CostSummary{}
	}
	return spec.CostSummary{
		Cumulative: map[string]*big.Int{dim: big.NewInt(0)},
		DeltaLow:   map[string]*big.Int{dim: big.NewInt(-n)},
		DeltaHigh:  map[string]*big.Int{dim: big.NewInt(-n)},
		Peak:       map[string]*big.Int{dim: big.NewInt(0)},
		Depth:      1,
	}
}

// Step returns a CostSummary representing a cumulative-only cost of n units on dim:
// C = n, Delta = 0, P = 0, D = 1.
func Step(dim string, n int64) spec.CostSummary {
	if n <= 0 {
		return spec.CostSummary{}
	}
	return spec.CostSummary{
		Cumulative: map[string]*big.Int{dim: big.NewInt(n)},
		DeltaLow:   map[string]*big.Int{dim: big.NewInt(0)},
		DeltaHigh:  map[string]*big.Int{dim: big.NewInt(0)},
		Peak:       map[string]*big.Int{dim: big.NewInt(0)},
		Depth:      1,
	}
}

var bigZero = big.NewInt(0)

func bigVal(m map[string]*big.Int, k string) *big.Int {
	if v := m[k]; v != nil {
		return v
	}
	return bigZero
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

func costHasDims(s spec.CostSummary) bool {
	return len(s.Cumulative) > 0 || len(s.DeltaLow) > 0 || len(s.DeltaHigh) > 0 || len(s.Peak) > 0
}

func appendMapDims(dims []string, m map[string]*big.Int) []string {
	for k := range m {
		found := false
		for _, d := range dims {
			if d == k {
				found = true
				break
			}
		}
		if !found {
			dims = append(dims, k)
		}
	}
	return dims
}

func appendSummaryDims(dims []string, s spec.CostSummary) []string {
	dims = appendMapDims(dims, s.Cumulative)
	dims = appendMapDims(dims, s.DeltaLow)
	dims = appendMapDims(dims, s.DeltaHigh)
	return appendMapDims(dims, s.Peak)
}

func newSizedCost(n int, depth uint64) spec.CostSummary {
	return spec.CostSummary{
		Cumulative: make(map[string]*big.Int, n),
		DeltaLow:   make(map[string]*big.Int, n),
		DeltaHigh:  make(map[string]*big.Int, n),
		Peak:       make(map[string]*big.Int, n),
		Depth:      depth,
	}
}

func bigNonNegInPlace(v *big.Int) *big.Int {
	if v.Sign() < 0 {
		v.SetInt64(0)
	}
	return v
}

// Seq composes two sequential blocks a then b componentwise per dimension:
// C = Ca + Cb, Delta = Delta_a + Delta_b, P = max(Pa, DeltaHigh_a + Pb), D = Da + Db.
func (an *Analyzer) Seq(a, b spec.CostSummary) spec.CostSummary {
	depth := satAddUint64(a.Depth, b.Depth)
	if !costHasDims(a) && !costHasDims(b) {
		return spec.CostSummary{Depth: depth}
	}
	var dimBuf [8]string
	dims := appendSummaryDims(appendSummaryDims(dimBuf[:0], a), b)
	out := newSizedCost(len(dims), depth)
	for _, dim := range dims {
		out.Cumulative[dim] = new(big.Int).Add(bigVal(a.Cumulative, dim), bigVal(b.Cumulative, dim))
		out.DeltaLow[dim] = new(big.Int).Add(bigVal(a.DeltaLow, dim), bigVal(b.DeltaLow, dim))
		dha := bigVal(a.DeltaHigh, dim)
		out.DeltaHigh[dim] = new(big.Int).Add(dha, bigVal(b.DeltaHigh, dim))

		pa := bigVal(a.Peak, dim)
		peakB := new(big.Int).Add(dha, bigVal(b.Peak, dim))
		if pa.Cmp(peakB) >= 0 {
			peakB.Set(pa)
		}
		out.Peak[dim] = bigNonNegInPlace(peakB)
	}
	return out
}

// Branch joins two exclusive branches from a common entry componentwise:
// C = max(Ca, Cb), P = max(Pa, Pb), D = max(Da, Db),
// DeltaLow = min(DeltaLow_a, DeltaLow_b), DeltaHigh = max(DeltaHigh_a, DeltaHigh_b).
func (an *Analyzer) Branch(a, b spec.CostSummary) spec.CostSummary {
	depth := a.Depth
	if b.Depth > depth {
		depth = b.Depth
	}
	if !costHasDims(a) && !costHasDims(b) {
		return spec.CostSummary{Depth: depth}
	}
	var dimBuf [8]string
	dims := appendSummaryDims(appendSummaryDims(dimBuf[:0], a), b)
	out := newSizedCost(len(dims), depth)
	for _, dim := range dims {
		out.Cumulative[dim] = bigMax(bigVal(a.Cumulative, dim), bigVal(b.Cumulative, dim))
		out.DeltaLow[dim] = bigMin(bigVal(a.DeltaLow, dim), bigVal(b.DeltaLow, dim))
		out.DeltaHigh[dim] = bigMax(bigVal(a.DeltaHigh, dim), bigVal(b.DeltaHigh, dim))
		out.Peak[dim] = bigNonNegInPlace(bigMax(bigVal(a.Peak, dim), bigVal(b.Peak, dim)))
	}
	return out
}

// Parallel composes two independent parallel children componentwise:
// C = Ca + Cb, P = Pa + Pb, Delta = Delta_a + Delta_b, D = max(Da, Db) + spawnJoinDepth.
func (an *Analyzer) Parallel(a, b spec.CostSummary, spawnJoinDepth uint64) spec.CostSummary {
	maxD := a.Depth
	if b.Depth > maxD {
		maxD = b.Depth
	}
	depth := satAddUint64(maxD, spawnJoinDepth)
	if !costHasDims(a) && !costHasDims(b) {
		return spec.CostSummary{Depth: depth}
	}
	var dimBuf [8]string
	dims := appendSummaryDims(appendSummaryDims(dimBuf[:0], a), b)
	out := newSizedCost(len(dims), depth)
	for _, dim := range dims {
		out.Cumulative[dim] = new(big.Int).Add(bigVal(a.Cumulative, dim), bigVal(b.Cumulative, dim))
		out.DeltaLow[dim] = new(big.Int).Add(bigVal(a.DeltaLow, dim), bigVal(b.DeltaLow, dim))
		out.DeltaHigh[dim] = new(big.Int).Add(bigVal(a.DeltaHigh, dim), bigVal(b.DeltaHigh, dim))
		out.Peak[dim] = bigNonNegInPlace(new(big.Int).Add(bigVal(a.Peak, dim), bigVal(b.Peak, dim)))
	}
	return out
}

// Loop summarizes an exact loop of count identical iterations:
// If count == 0, all coordinates are zero.
// Otherwise: C = n*C_body, Delta = n*Delta_body,
// P = P_body + max(0, (n-1)*DeltaHigh_body), D = n*D_body.
func (an *Analyzer) Loop(body spec.CostSummary, count uint64) spec.CostSummary {
	if count == 0 {
		return spec.CostSummary{}
	}
	depth := satMulUint64(count, body.Depth)
	if !costHasDims(body) {
		return spec.CostSummary{Depth: depth}
	}
	var dimBuf [8]string
	dims := appendSummaryDims(dimBuf[:0], body)
	out := newSizedCost(len(dims), depth)
	n := new(big.Int).SetUint64(count)
	var nMinus1 *big.Int
	if count > 1 {
		nMinus1 = new(big.Int).SetUint64(count - 1)
	}
	for _, dim := range dims {
		out.Cumulative[dim] = new(big.Int).Mul(n, bigVal(body.Cumulative, dim))
		out.DeltaLow[dim] = new(big.Int).Mul(n, bigVal(body.DeltaLow, dim))
		dh := bigVal(body.DeltaHigh, dim)
		out.DeltaHigh[dim] = new(big.Int).Mul(n, dh)

		p := new(big.Int).Set(bigVal(body.Peak, dim))
		if nMinus1 != nil && dh.Sign() > 0 {
			p.Add(p, new(big.Int).Mul(nMinus1, dh))
		}
		out.Peak[dim] = bigNonNegInPlace(p)
	}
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

const (
	// Shared evaluation step budget across an entire EvalCostExpr call tree
	// so nested symbolic CostSums cannot cause exponential blowup.
	maxCostEvalSteps = 4096
	// Maximum univariate polynomial degree supported by closed-form Faulhaber summation.
	maxFaulhaberDegree = 16
	// Small budgeted fallback unroll cap used only for non-polynomial bodies (e.g. index-dependent CostMax).
	smallFallbackUnroll uint64 = 256
)

var (
	bernoulliOnce sync.Once
	bernoulliNums []*big.Rat
)

// initBernoulli precomputes first Bernoulli numbers B_0 .. B_{maxFaulhaberDegree+1}
// with B_1 = -1/2 for exact Faulhaber summation sum_{i=0}^{N-1} i^d.
func initBernoulli() {
	bernoulliOnce.Do(func() {
		n := maxFaulhaberDegree + 2
		bernoulliNums = make([]*big.Rat, n)
		bernoulliNums[0] = big.NewRat(1, 1)
		for m := 1; m < n; m++ {
			sum := new(big.Rat)
			for k := 0; k < m; k++ {
				binom := new(big.Int).Binomial(int64(m+1), int64(k))
				term := new(big.Rat).Mul(new(big.Rat).SetInt(binom), bernoulliNums[k])
				sum.Add(sum, term)
			}
			sum.Neg(sum)
			sum.Quo(sum, big.NewRat(int64(m+1), 1))
			bernoulliNums[m] = sum
		}
	})
}

// ratPoly represents sum_{d=0}^{len-1} coeffs[d] * x^d with exact rational coefficients.
type ratPoly []*big.Rat

func trimRatPoly(p ratPoly) ratPoly {
	for len(p) > 0 && (p[len(p)-1] == nil || p[len(p)-1].Sign() == 0) {
		p = p[:len(p)-1]
	}
	return p
}

func ratPolyConst(v *big.Int) ratPoly {
	if v == nil || v.Sign() == 0 {
		return nil
	}
	return ratPoly{new(big.Rat).SetInt(v)}
}

func ratPolyAdd(a, b ratPoly) ratPoly {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	if n == 0 {
		return nil
	}
	out := make(ratPoly, n)
	for i := 0; i < n; i++ {
		r := new(big.Rat)
		if i < len(a) && a[i] != nil {
			r.Add(r, a[i])
		}
		if i < len(b) && b[i] != nil {
			r.Add(r, b[i])
		}
		out[i] = r
	}
	return trimRatPoly(out)
}

func ratPolyScale(p ratPoly, c *big.Rat) ratPoly {
	if len(p) == 0 || c == nil || c.Sign() == 0 {
		return nil
	}
	out := make(ratPoly, len(p))
	for i, coeff := range p {
		if coeff != nil && coeff.Sign() != 0 {
			out[i] = new(big.Rat).Mul(coeff, c)
		} else {
			out[i] = new(big.Rat)
		}
	}
	return trimRatPoly(out)
}

func ratPolyMul(a, b ratPoly, maxDeg int) (ratPoly, bool) {
	a = trimRatPoly(a)
	b = trimRatPoly(b)
	if len(a) == 0 || len(b) == 0 {
		return nil, true
	}
	deg := (len(a) - 1) + (len(b) - 1)
	if deg > maxDeg {
		return nil, false
	}
	out := make(ratPoly, deg+1)
	for i := range out {
		out[i] = new(big.Rat)
	}
	tmp := new(big.Rat)
	for i, ca := range a {
		if ca == nil || ca.Sign() == 0 {
			continue
		}
		for j, cb := range b {
			if cb == nil || cb.Sign() == 0 {
				continue
			}
			tmp.Mul(ca, cb)
			out[i+j].Add(out[i+j], tmp)
		}
	}
	return trimRatPoly(out), true
}

// ratPolyCompose returns outer(inner(x)) via Horner's method.
func ratPolyCompose(outer, inner ratPoly, maxDeg int) (ratPoly, bool) {
	outer = trimRatPoly(outer)
	inner = trimRatPoly(inner)
	if len(outer) == 0 {
		return nil, true
	}
	if len(outer) == 1 {
		return ratPoly{new(big.Rat).Set(outer[0])}, true
	}
	if (len(outer)-1)*max(0, len(inner)-1) > maxDeg {
		return nil, false
	}
	acc := ratPoly{new(big.Rat).Set(outer[len(outer)-1])}
	for i := len(outer) - 2; i >= 0; i-- {
		var ok bool
		acc, ok = ratPolyMul(acc, inner, maxDeg)
		if !ok {
			return nil, false
		}
		if outer[i] != nil && outer[i].Sign() != 0 {
			acc = ratPolyAdd(acc, ratPoly{new(big.Rat).Set(outer[i])})
		}
	}
	return trimRatPoly(acc), true
}

// faulhaberPowerPoly returns the closed-form polynomial S_d(N) = sum_{i=0}^{N-1} i^d.
func faulhaberPowerPoly(d int) ratPoly {
	initBernoulli()
	out := make(ratPoly, d+2)
	for i := range out {
		out[i] = new(big.Rat)
	}
	invD1 := big.NewRat(1, int64(d+1))
	for k := 0; k <= d; k++ {
		bk := bernoulliNums[k]
		if bk.Sign() == 0 {
			continue
		}
		binom := new(big.Int).Binomial(int64(d+1), int64(k))
		c := new(big.Rat).SetInt(binom)
		c.Mul(c, bk)
		c.Mul(c, invD1)
		out[d+1-k].Add(out[d+1-k], c)
	}
	return trimRatPoly(out)
}

// faulhaberSumPoly returns R(N) = sum_{i=0}^{N-1} P(i) in closed form.
func faulhaberSumPoly(p ratPoly, maxDeg int) (ratPoly, bool) {
	p = trimRatPoly(p)
	if len(p) == 0 {
		return nil, true
	}
	if len(p) > maxDeg {
		return nil, false
	}
	var acc ratPoly
	for d, c := range p {
		if c == nil || c.Sign() == 0 {
			continue
		}
		sd := faulhaberPowerPoly(d)
		acc = ratPolyAdd(acc, ratPolyScale(sd, c))
	}
	return trimRatPoly(acc), true
}

// evalRatPolyAtInt evaluates p(n) via Horner's method and returns the exact integer result.
func evalRatPolyAtInt(p ratPoly, n *big.Int) (*big.Int, bool) {
	p = trimRatPoly(p)
	if len(p) == 0 {
		return big.NewInt(0), true
	}
	nr := new(big.Rat).SetInt(n)
	acc := new(big.Rat).Set(p[len(p)-1])
	for i := len(p) - 2; i >= 0; i-- {
		acc.Mul(acc, nr)
		if p[i] != nil {
			acc.Add(acc, p[i])
		}
	}
	if !acc.IsInt() {
		return nil, false
	}
	return new(big.Int).Set(acc.Num()), true
}

func exprMentionsFreeVar(expr spec.CostExpr, name string) bool {
	switch expr.Tag {
	case spec.CostVar:
		return expr.Var == name
	case spec.CostAdd, spec.CostMul, spec.CostMax:
		for _, ch := range expr.Children {
			if exprMentionsFreeVar(ch, name) {
				return true
			}
		}
	case spec.CostSum:
		if expr.Limit != nil && exprMentionsFreeVar(*expr.Limit, name) {
			return true
		}
		if expr.BoundVar != name {
			for _, ch := range expr.Children {
				if exprMentionsFreeVar(ch, name) {
					return true
				}
			}
		}
	}
	return false
}

// extractPolyExpr attempts to represent expr as a univariate polynomial in
// varName under pointEnv (where all non-varName free variables are concrete
// integers), charging every node against the shared step budget.
func extractPolyExpr(expr spec.CostExpr, varName string, pointEnv map[string]*big.Int, budget *int) (ratPoly, bool) {
	if *budget <= 0 {
		return nil, false
	}
	*budget--

	switch expr.Tag {
	case spec.CostConst:
		return ratPolyConst(nonNegBig(expr.Const)), true

	case spec.CostVar:
		if expr.Var == varName {
			return ratPoly{big.NewRat(0, 1), big.NewRat(1, 1)}, true
		}
		if v, ok := pointEnv[expr.Var]; ok && v != nil {
			return ratPolyConst(v), true
		}
		return nil, false

	case spec.CostAdd:
		var acc ratPoly
		for _, ch := range expr.Children {
			p, ok := extractPolyExpr(ch, varName, pointEnv, budget)
			if !ok {
				return nil, false
			}
			acc = ratPolyAdd(acc, p)
		}
		return acc, true

	case spec.CostMul:
		acc := ratPolyConst(big.NewInt(1))
		for _, ch := range expr.Children {
			p, ok := extractPolyExpr(ch, varName, pointEnv, budget)
			if !ok {
				// If a later factor is identically zero, 0 * anything == 0.
				for _, rest := range expr.Children {
					if rest.Tag == spec.CostConst && nonNegBig(rest.Const).Sign() == 0 {
						return nil, true
					}
				}
				return nil, false
			}
			if len(p) == 0 {
				return nil, true
			}
			var mulOK bool
			acc, mulOK = ratPolyMul(acc, p, maxFaulhaberDegree)
			if !mulOK {
				return nil, false
			}
		}
		return acc, true

	case spec.CostMax:
		if len(expr.Children) == 0 {
			return nil, true
		}
		var maxVal *big.Int
		for _, ch := range expr.Children {
			p, ok := extractPolyExpr(ch, varName, pointEnv, budget)
			if !ok || len(p) > 1 {
				return nil, false
			}
			var v *big.Int
			if len(p) == 0 {
				v = big.NewInt(0)
			} else if p[0].IsInt() {
				v = p[0].Num()
			} else {
				return nil, false
			}
			if maxVal == nil || v.Cmp(maxVal) > 0 {
				maxVal = new(big.Int).Set(v)
			}
		}
		return ratPolyConst(maxVal), true

	case spec.CostSum:
		if expr.Limit == nil || len(expr.Children) == 0 {
			return nil, true
		}
		limPoly, ok := extractPolyExpr(*expr.Limit, varName, pointEnv, budget)
		if !ok {
			return nil, false
		}
		if len(limPoly) == 0 {
			return nil, true
		}
		body := expr.Children[0]
		// If varName does not appear free in the inner body, extract body as a
		// polynomial in BoundVar, apply Faulhaber's formula, and compose with limPoly.
		if expr.BoundVar == varName || !exprMentionsFreeVar(body, varName) {
			innerPoly, okBody := extractPolyExpr(body, expr.BoundVar, pointEnv, budget)
			if !okBody {
				return nil, false
			}
			sumPoly, okSum := faulhaberSumPoly(innerPoly, maxFaulhaberDegree)
			if !okSum {
				return nil, false
			}
			return ratPolyCompose(sumPoly, limPoly, maxFaulhaberDegree)
		}
		return nil, false

	default:
		return nil, false
	}
}

// evalFaulhaberCapped evaluates sum_{i=0}^{limit-1} bodyPoly(i) via Faulhaber's
// closed-form polynomial formula, saturating cleanly at bound without computing
// huge powers when limit exceeds bound + deg(bodyPoly) + 1.
func evalFaulhaberCapped(bodyPoly ratPoly, limit, bound *big.Int) (val *big.Int, exceeded bool, ok bool) {
	bodyPoly = trimRatPoly(bodyPoly)
	if len(bodyPoly) == 0 || limit == nil || limit.Sign() <= 0 {
		return big.NewInt(0), false, true
	}
	// Since every CostExpr takes nonnegative integer values on nonnegative integer i,
	// a nonzero polynomial of degree d has at most d roots, so for limit >= bound+d+1
	// at least bound+1 terms are >= 1, guaranteeing sum >= bound+1 > bound.
	deg := len(bodyPoly) - 1
	thresh := new(big.Int).Add(bound, big.NewInt(int64(deg+1)))
	if limit.Cmp(thresh) >= 0 {
		return new(big.Int).Set(bound), true, true
	}
	sumPoly, okSum := faulhaberSumPoly(bodyPoly, maxFaulhaberDegree+1)
	if !okSum {
		return nil, false, false
	}
	res, okEval := evalRatPolyAtInt(sumPoly, limit)
	if !okEval {
		return nil, false, false
	}
	if res.Sign() < 0 {
		res.SetInt64(0)
	}
	if res.Cmp(bound) > 0 {
		return new(big.Int).Set(bound), true, true
	}
	return res, false, true
}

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

	budget := maxCostEvalSteps
	res := evalCostExprExact(expr, exactEnv, sat, &budget)
	lo := satBig(res.low, sat)
	if res.unboundedHigh {
		return Interval{Low: lo, High: new(big.Int).Set(sat)}
	}
	return Interval{Low: lo, High: satBig(res.high, sat)}
}

func evalCostExprExact(expr spec.CostExpr, env map[string]exactInterval, bound *big.Int, budget *int) exactInterval {
	if *budget <= 0 {
		return exactInterval{low: big.NewInt(0), unboundedHigh: true}
	}
	*budget--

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
			acc = addExact(acc, evalCostExprExact(ch, env, bound, budget), bound)
		}
		return acc

	case spec.CostMul:
		acc := exactInterval{low: big.NewInt(1), high: big.NewInt(1)}
		for _, ch := range expr.Children {
			acc = mulExact(acc, evalCostExprExact(ch, env, bound, budget), bound)
		}
		return acc.clamp(bound)

	case spec.CostMax:
		if len(expr.Children) == 0 {
			return exactInterval{low: big.NewInt(0), high: big.NewInt(0)}
		}
		acc := evalCostExprExact(expr.Children[0], env, bound, budget)
		for _, ch := range expr.Children[1:] {
			acc = maxExact(acc, evalCostExprExact(ch, env, bound, budget), bound)
		}
		return acc

	case spec.CostSum:
		// Finite summation over BoundVar in [0, Limit-1].
		if expr.Limit == nil || len(expr.Children) == 0 {
			return exactInterval{low: big.NewInt(0), high: big.NewInt(0)}
		}
		// Evaluate Limit with a bound strictly above bound+maxFaulhaberDegree+2 (and uint64 max)
		// so limits are never prematurely saturated before Faulhaber summation.
		limitBound := new(big.Int).SetUint64(math.MaxUint64)
		limitBound.Add(limitBound, big.NewInt(2))
		minLim := new(big.Int).Add(bound, big.NewInt(int64(maxFaulhaberDegree+2)))
		if minLim.Cmp(limitBound) > 0 {
			limitBound = minLim
		}
		lim := evalCostExprExact(*expr.Limit, env, limitBound, budget)
		if lim.isZero() {
			return exactInterval{low: big.NewInt(0), high: big.NewInt(0)}
		}

		body := expr.Children[0]
		subEnv := make(map[string]exactInterval, len(env)+1)
		lowPoint := make(map[string]*big.Int, len(env))
		highPoint := make(map[string]*big.Int, len(env))
		for k, v := range env {
			subEnv[k] = v
			if k != expr.BoundVar {
				lowPoint[k] = v.low
				if !v.unboundedHigh && v.high != nil {
					highPoint[k] = v.high
				}
			}
		}

		// 1. Closed-form polynomial summation via Faulhaber's formulas (O(deg^2), zero unrolling).
		//    Because all CostExpr operations are monotonically nondecreasing, evaluating
		//    the polynomial at lowPoint/lim.low and highPoint/lim.high yields exact bounds.
		var loSum *big.Int
		haveLo := false
		if lowPoly, okPoly := extractPolyExpr(body, expr.BoundVar, lowPoint, budget); okPoly {
			if val, _, okEval := evalFaulhaberCapped(lowPoly, lim.low, bound); okEval {
				loSum = val
				haveLo = true
			}
		}

		var hiSum *big.Int
		hiUnbounded := false
		haveHi := false
		if lim.unboundedHigh {
			// Check whether body is identically zero even for unbounded index (0 * N == 0).
			subEnv[expr.BoundVar] = exactInterval{low: big.NewInt(0), unboundedHigh: true}
			bodyInf := evalCostExprExact(body, subEnv, bound, budget)
			if bodyInf.isZero() {
				hiSum = big.NewInt(0)
				hiUnbounded = false
				haveHi = true
			} else {
				hiSum = new(big.Int).Set(bound)
				hiUnbounded = true
				haveHi = true
			}
		} else if highPoly, okPoly := extractPolyExpr(body, expr.BoundVar, highPoint, budget); okPoly {
			if val, exc, okEval := evalFaulhaberCapped(highPoly, lim.high, bound); okEval {
				hiSum = val
				hiUnbounded = exc
				haveHi = true
			}
		}

		if haveLo && haveHi {
			return exactInterval{low: loSum, high: hiSum, unboundedHigh: hiUnbounded}.clamp(bound)
		}

		// 2. Fallback for non-polynomial bodies (e.g. index-dependent CostMax or degree > cap):
		//    bounded small unroll under the shared step budget, or sound interval bound.
		if !lim.unboundedHigh && lim.high.IsUint64() && lim.high.Uint64() <= smallFallbackUnroll && *budget > 0 {
			loCount := lim.low.Uint64()
			hiCount := lim.high.Uint64()
			if !haveLo {
				loSum = big.NewInt(0)
			}
			if !haveHi {
				hiSum = big.NewInt(0)
			}
			for i := uint64(0); i < hiCount; i++ {
				if *budget <= 0 {
					if !haveHi {
						hiUnbounded = true
					}
					break
				}
				idx := new(big.Int).SetUint64(i)
				subEnv[expr.BoundVar] = exactInterval{low: idx, high: new(big.Int).Set(idx)}
				bodyIv := evalCostExprExact(body, subEnv, bound, budget)
				if !haveLo && i < loCount && loSum.Cmp(bound) < 0 {
					loSum.Add(loSum, bodyIv.low)
					if loSum.Cmp(bound) > 0 {
						loSum = new(big.Int).Set(bound)
					}
				}
				if !haveHi && !hiUnbounded {
					if bodyIv.unboundedHigh {
						hiUnbounded = true
					} else {
						hiSum.Add(hiSum, bodyIv.high)
						if hiSum.Cmp(bound) > 0 {
							hiUnbounded = true
						}
					}
				}
				hiAtBound := haveHi || hiUnbounded || hiSum.Cmp(bound) >= 0
				loAtBound := haveLo || loSum.Cmp(bound) >= 0 || i+1 >= loCount
				if hiAtBound && loAtBound {
					if !haveHi && i+1 < hiCount {
						hiUnbounded = true
					}
					break
				}
			}
			return exactInterval{low: loSum, high: hiSum, unboundedHigh: hiUnbounded}.clamp(bound)
		}

		// Sound conservative interval evaluation over the full index range.
		if !haveLo {
			loSum = big.NewInt(0)
			if lim.low.Sign() > 0 {
				maxLoIdx := new(big.Int).Sub(lim.low, big.NewInt(1))
				subEnv[expr.BoundVar] = exactInterval{low: big.NewInt(0), high: maxLoIdx}
				loBody := evalCostExprExact(body, subEnv, bound, budget)
				loSum = new(big.Int).Mul(lim.low, loBody.low)
				if loSum.Cmp(bound) > 0 {
					loSum = new(big.Int).Set(bound)
				}
			}
		}
		if !haveHi {
			if lim.unboundedHigh {
				subEnv[expr.BoundVar] = exactInterval{low: big.NewInt(0), unboundedHigh: true}
			} else {
				maxIdx := new(big.Int).Sub(lim.high, big.NewInt(1))
				if maxIdx.Sign() < 0 {
					maxIdx.SetInt64(0)
				}
				subEnv[expr.BoundVar] = exactInterval{low: big.NewInt(0), high: maxIdx}
			}
			bodyIv := evalCostExprExact(body, subEnv, bound, budget)
			hiTotal := mulExact(lim, bodyIv, bound)
			hiSum = hiTotal.high
			hiUnbounded = hiTotal.unboundedHigh
		}
		return exactInterval{low: loSum, high: hiSum, unboundedHigh: hiUnbounded}.clamp(bound)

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
		if cs.Depth > 0 {
			checks = append(checks, check{"depth", "critical_path", new(big.Int).SetUint64(cs.Depth), prof.MaxExpandedSteps})
		}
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
