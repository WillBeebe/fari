// Package media joins timed measurements from bounded, scoped media sources.
// The host owns immutable buffers. A reference or measurement never grants
// permission to access one.
package media

import (
	"errors"
	"math/big"
)

// Clock counts ticks of Num/Den seconds. Different IDs have unrelated origins.
type Clock struct {
	ID       string
	Num, Den uint64
}

// Interval denotes [Start, End) in the named source's ticks.
type Interval struct{ Start, End int64 }

// Mapping aligns the source origin to Offset ticks on the destination clock.
// Error is the maximum absolute alignment error, in destination ticks.
type Mapping struct {
	Offset int64
	Error  uint64
}

var ErrClock = errors.New("media: invalid clock, mapping or timestamp")

func alignment(from, to Clock, m *Mapping) (Mapping, error) {
	if !label(from.ID) || !label(to.ID) || from.Num == 0 || from.Den == 0 || to.Num == 0 || to.Den == 0 {
		return Mapping{}, ErrClock
	}
	if from.ID == to.ID {
		if from != to || (m != nil && *m != (Mapping{})) {
			return Mapping{}, ErrClock
		}
		return Mapping{}, nil
	}
	if m == nil {
		return Mapping{}, ErrClock
	}
	return *m, nil
}

func bigUint(n uint64) *big.Int { return new(big.Int).SetUint64(n) }

func position(t int64, from, to Clock, offset int64) *big.Rat {
	n := big.NewInt(t)
	n.Mul(n, bigUint(from.Num)).Mul(n, bigUint(to.Den))
	d := new(big.Int).Mul(bigUint(from.Den), bigUint(to.Num))
	q := new(big.Rat).SetFrac(n, d)
	return q.Add(q, new(big.Rat).SetInt64(offset))
}

// Use exact integer arithmetic, including negative timestamps. The lower
// endpoint and watermarks round down. The upper endpoint rounds up.
func project(t int64, from, to Clock, m Mapping, upper bool) (int64, error) {
	if from == to && m == (Mapping{}) {
		return t, nil
	}
	point := position(t, from, to, m.Offset)
	q, rem := new(big.Int).DivMod(point.Num(), point.Denom(), new(big.Int))
	if upper {
		if rem.Sign() != 0 {
			q.Add(q, big.NewInt(1))
		}
		q.Add(q, bigUint(m.Error))
	} else {
		q.Sub(q, bigUint(m.Error))
	}
	if !q.IsInt64() {
		return 0, ErrClock
	}
	return q.Int64(), nil
}

// MapInterval returns a conservative envelope on the destination clock.
// Callers must supply a mapping across distinct clocks, even at equal rates.
func MapInterval(from, to Clock, mapping *Mapping, span Interval) (Interval, error) {
	m, err := alignment(from, to, mapping)
	if err != nil || span.Start >= span.End {
		return Interval{}, ErrClock
	}
	lo, err := project(span.Start, from, to, m, false)
	if err != nil {
		return Interval{}, err
	}
	hi, err := project(span.End, from, to, m, true)
	if err != nil {
		return Interval{}, err
	}
	return Interval{lo, hi}, nil
}

// Overlap tests two evidence indices on the update's clock. Rounding the
// projected envelopes out to whole ticks can create false overlaps. Instead,
// compare the exact endpoints under both extremes of the relative offset.
// Measurements sharing an origin move together, so their common error cancels.
func (u Update) Overlap(i, j int) (possible, certain bool, err error) {
	if i < 0 || i >= len(u.Evidence) || j < 0 || j >= len(u.Evidence) {
		return false, false, ErrInvalid
	}
	a, b := u.Evidence[i], u.Evidence[j]
	for _, m := range []Measurement{a, b} {
		if _, err := alignment(m.Source.Clock, u.Clock, &Mapping{m.Offset, m.Uncertainty}); err != nil || m.Interval.Start >= m.Interval.End {
			return false, false, ErrClock
		}
	}
	if a.Source.Clock.ID == b.Source.Clock.ID {
		if a.Source.Clock != b.Source.Clock || a.Offset != b.Offset || a.Uncertainty != b.Uncertainty {
			return false, false, ErrClock
		}
		overlap := a.Interval.Start < b.Interval.End && b.Interval.Start < a.Interval.End
		return overlap, overlap, nil
	}
	margin := new(big.Rat).SetInt(new(big.Int).Add(bigUint(a.Uncertainty), bigUint(b.Uncertainty)))
	// Both end-to-start distances must be strictly positive for half-open intervals.
	distance := func(x, y Measurement) *big.Rat {
		end := position(x.Interval.End, x.Source.Clock, u.Clock, x.Offset)
		start := position(y.Interval.Start, y.Source.Clock, u.Clock, y.Offset)
		return end.Sub(end, start)
	}
	d := distance(a, b)
	if other := distance(b, a); other.Cmp(d) < 0 {
		d = other
	}
	return d.Cmp(new(big.Rat).Neg(margin)) > 0, d.Cmp(margin) > 0, nil
}
