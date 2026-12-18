package bounds

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

var (
	bigZero      = big.NewInt(0)
	bigOne       = big.NewInt(1)
	bigHundred   = big.NewInt(100)
	bigMaxUint64 = new(big.Int).SetUint64(math.MaxUint64)
)

// ParseUnitLiteral parses raw unsigned decimal digits and an optional unit suffix
// into a normalized exact *big.Int value and canonical spec.Dim.
// Values exceeding MaxUint64 are rejected with F4-BOUND.
func (p *Prover) ParseUnitLiteral(raw, suffix string, span spec.Span) (*big.Int, spec.Dim, *spec.Diag) {
	return ParseUnitLiteral(raw, suffix, span)
}

// ParseUnitLiteral is the standalone form of Prover.ParseUnitLiteral.
func ParseUnitLiteral(raw, suffix string, span spec.Span) (*big.Int, spec.Dim, *spec.Diag) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "_", "")
	if cleaned == "" {
		return nil, spec.Dim{}, spec.NewDiag(spec.ErrBound, span, "empty numeric literal")
	}
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] < '0' || cleaned[i] > '9' {
			return nil, spec.Dim{}, spec.NewDiag(spec.ErrBound, span, "invalid unsigned integer literal %q", raw)
		}
	}
	val, ok := new(big.Int).SetString(cleaned, 10)
	if !ok || val.Sign() < 0 {
		return nil, spec.Dim{}, spec.NewDiag(spec.ErrBound, span, "invalid unsigned integer literal %q", raw)
	}

	var mult uint64
	var dim spec.Dim
	switch suffix {
	case "":
		mult = 1
		dim = spec.DimOne()
	case "ms":
		mult = 1
		dim = spec.DimBase(spec.DimBaseMS)
	case "s":
		mult = 1000
		dim = spec.DimBase(spec.DimBaseMS)
	case "m":
		mult = 60_000
		dim = spec.DimBase(spec.DimBaseMS)
	case "h":
		mult = 3_600_000
		dim = spec.DimBase(spec.DimBaseMS)
	case "d":
		mult = 86_400_000
		dim = spec.DimBase(spec.DimBaseMS)
	case "k":
		mult = 1000
		dim = spec.DimOne()
	case "M":
		mult = 1_000_000
		dim = spec.DimOne()
	case "G":
		mult = 1_000_000_000
		dim = spec.DimOne()
	case "B", "bytes":
		mult = 1
		dim = spec.DimBase(spec.DimBaseBytes)
	case "KiB":
		mult = 1024
		dim = spec.DimBase(spec.DimBaseBytes)
	case "MiB":
		mult = 1024 * 1024
		dim = spec.DimBase(spec.DimBaseBytes)
	case "GiB":
		mult = 1024 * 1024 * 1024
		dim = spec.DimBase(spec.DimBaseBytes)
	case "%":
		mult = 1
		dim = spec.DimBase(spec.DimBasePercent)
	default:
		return nil, spec.Dim{}, spec.NewDiag(spec.ErrUnit, span, "unknown unit suffix %q", suffix)
	}

	norm := new(big.Int).Mul(val, new(big.Int).SetUint64(mult))
	if norm.Cmp(bigMaxUint64) > 0 {
		return nil, spec.Dim{}, spec.NewDiag(spec.ErrBound, span, "literal %s%s (%s) overflows uint64", raw, suffix, norm.String())
	}
	return norm, dim, nil
}

// Interval represents a closed non-negative uint64 interval [Low, High] with dimension Dim.
type Interval struct {
	Low  *big.Int
	High *big.Int
	Dim  spec.Dim
}

// NewInterval constructs a validated [low, high] interval within [0, MaxUint64].
func NewInterval(low, high *big.Int, dim spec.Dim, span spec.Span) (Interval, *spec.Diag) {
	if low == nil || high == nil {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "interval bounds must be non-nil")
	}
	if low.Sign() < 0 || high.Cmp(low) < 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "invalid interval [%s, %s]", low, high)
	}
	if high.Cmp(bigMaxUint64) > 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "interval upper bound %s overflows uint64", high)
	}
	return Interval{
		Low:  new(big.Int).Set(low),
		High: new(big.Int).Set(high),
		Dim:  dim,
	}, nil
}

// AddInterval computes [a+c, b+d] for matching dimensions, checking uint64 overflow.
func AddInterval(x, y Interval, span spec.Span) (Interval, *spec.Diag) {
	if d := checkIntervalBounds(x, span); d != nil {
		return Interval{}, d
	}
	if d := checkIntervalBounds(y, span); d != nil {
		return Interval{}, d
	}
	if !x.Dim.Equal(y.Dim) {
		return Interval{}, spec.NewDiag(spec.ErrUnit, span, "cannot add %s and %s", x.Dim, y.Dim).
			WithExpectedInferred(x.Dim.String(), y.Dim.String())
	}
	lo := new(big.Int).Add(x.Low, y.Low)
	hi := new(big.Int).Add(x.High, y.High)
	if hi.Cmp(bigMaxUint64) > 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "addition upper bound %s overflows uint64", hi)
	}
	return Interval{Low: lo, High: hi, Dim: x.Dim}, nil
}

// SubInterval computes [max(0, a-d), b-c] for matching dimensions.
// When provedGeq is false, x.Low must be >= y.High; otherwise F4-BOUND is returned.
func SubInterval(x, y Interval, provedGeq bool, span spec.Span) (Interval, *spec.Diag) {
	if d := checkIntervalBounds(x, span); d != nil {
		return Interval{}, d
	}
	if d := checkIntervalBounds(y, span); d != nil {
		return Interval{}, d
	}
	if !x.Dim.Equal(y.Dim) {
		return Interval{}, spec.NewDiag(spec.ErrUnit, span, "cannot subtract %s and %s", x.Dim, y.Dim).
			WithExpectedInferred(x.Dim.String(), y.Dim.String())
	}
	if !provedGeq && x.Low.Cmp(y.High) < 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "subtraction may underflow: [%s,%s] - [%s,%s]", x.Low, x.High, y.Low, y.High).
			WithWitness(fmt.Sprintf("left=%s, right=%s", x.Low, y.High))
	}
	if x.High.Cmp(y.Low) < 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "subtraction upper bound %s - %s is negative", x.High, y.Low)
	}
	lo := new(big.Int).Sub(x.Low, y.High)
	if lo.Sign() < 0 {
		lo.SetInt64(0)
	}
	hi := new(big.Int).Sub(x.High, y.Low)
	return Interval{Low: lo, High: hi, Dim: x.Dim}, nil
}

// MulInterval computes [a*c, b*d] with product dimension, checking uint64 overflow.
func MulInterval(x, y Interval, span spec.Span) (Interval, *spec.Diag) {
	if d := checkIntervalBounds(x, span); d != nil {
		return Interval{}, d
	}
	if d := checkIntervalBounds(y, span); d != nil {
		return Interval{}, d
	}
	lo := new(big.Int).Mul(x.Low, y.Low)
	hi := new(big.Int).Mul(x.High, y.High)
	if hi.Cmp(bigMaxUint64) > 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "multiplication upper bound %s overflows uint64", hi)
	}
	return Interval{Low: lo, High: hi, Dim: x.Dim.Mul(y.Dim)}, nil
}

// DivInterval computes [floor(a/d), floor(b/c)] with quotient dimension, requiring c >= 1.
func DivInterval(x, y Interval, span spec.Span) (Interval, *spec.Diag) {
	if d := checkIntervalBounds(x, span); d != nil {
		return Interval{}, d
	}
	if d := checkIntervalBounds(y, span); d != nil {
		return Interval{}, d
	}
	if y.Low.Cmp(bigOne) < 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "division requires divisor lower bound >= 1, got %s", y.Low).
			WithWitness("divisor=0")
	}
	lo := new(big.Int).Quo(x.Low, y.High)
	hi := new(big.Int).Quo(x.High, y.Low)
	return Interval{Low: lo, High: hi, Dim: x.Dim.Div(y.Dim)}, nil
}

// PercentOfInterval computes [floor(a*c/100), floor(b*d/100)] where pct has Percent dimension
// and val is an ordinary quantity, preserving val.Dim and checking uint64 fit.
func PercentOfInterval(pct, val Interval, span spec.Span) (Interval, *spec.Diag) {
	if d := checkIntervalBounds(pct, span); d != nil {
		return Interval{}, d
	}
	if d := checkIntervalBounds(val, span); d != nil {
		return Interval{}, d
	}
	if !pct.Dim.IsPercent() {
		return Interval{}, spec.NewDiag(spec.ErrUnit, span, "percent_of requires Percent on left, got %s", pct.Dim).
			WithExpectedInferred("Percent", pct.Dim.String())
	}
	if val.Dim.IsPercent() {
		return Interval{}, spec.NewDiag(spec.ErrUnit, span, "percent_of requires an ordinary quantity on right, got Percent")
	}
	lo := new(big.Int).Mul(pct.Low, val.Low)
	lo.Quo(lo, bigHundred)
	hi := new(big.Int).Mul(pct.High, val.High)
	hi.Quo(hi, bigHundred)
	if hi.Cmp(bigMaxUint64) > 0 {
		return Interval{}, spec.NewDiag(spec.ErrBound, span, "percent_of upper bound %s overflows uint64", hi)
	}
	return Interval{Low: lo, High: hi, Dim: val.Dim}, nil
}

func checkIntervalBounds(x Interval, span spec.Span) *spec.Diag {
	if x.Low == nil || x.High == nil {
		return spec.NewDiag(spec.ErrBound, span, "interval bounds must be non-nil")
	}
	if x.Low.Sign() < 0 || x.High.Cmp(x.Low) < 0 {
		return spec.NewDiag(spec.ErrBound, span, "invalid interval [%s, %s]", x.Low, x.High)
	}
	return nil
}

// CheckFin rejects Fin<0> (or negative N) with F4-BOUND because Fin<0> has no inhabitants.
func CheckFin(n *big.Int, span spec.Span) *spec.Diag {
	if n == nil || n.Sign() <= 0 {
		return spec.NewDiag(spec.ErrBound, span, "Fin<%v> has no inhabitants", n)
	}
	return nil
}

// ArithErr classifies checked runtime arithmetic errors.
type ArithErr string

const (
	ArithOK           ArithErr = ""
	ArithOverflow     ArithErr = "Overflow"
	ArithUnderflow    ArithErr = "Underflow"
	ArithDivideByZero ArithErr = "DivideByZero"
)

// CheckedAdd computes a + b without wraparound.
func CheckedAdd(a, b uint64) (uint64, ArithErr) {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return 0, ArithOverflow
	}
	return sum, ArithOK
}

// CheckedSub computes a - b without wraparound.
func CheckedSub(a, b uint64) (uint64, ArithErr) {
	diff, borrow := bits.Sub64(a, b, 0)
	if borrow != 0 {
		return 0, ArithUnderflow
	}
	return diff, ArithOK
}

// CheckedMul computes a * b without wraparound.
func CheckedMul(a, b uint64) (uint64, ArithErr) {
	hi, lo := bits.Mul64(a, b)
	if hi != 0 {
		return 0, ArithOverflow
	}
	return lo, ArithOK
}

// CheckedDiv computes floor(a / b), returning ArithDivideByZero when b == 0.
func CheckedDiv(a, b uint64) (uint64, ArithErr) {
	if b == 0 {
		return 0, ArithDivideByZero
	}
	return a / b, ArithOK
}

// CheckedPercentOf computes floor(pct * val / 100) using a wide intermediate.
func CheckedPercentOf(pct, val uint64) (uint64, ArithErr) {
	hi, lo := bits.Mul64(pct, val)
	if hi >= 100 {
		return 0, ArithOverflow
	}
	q, _ := bits.Div64(hi, lo, 100)
	return q, ArithOK
}
