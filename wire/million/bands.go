package million

import (
	"fmt"
	"math"
)

// EncodeBands quantizes three ordered relative energies in dB on a
// 100 × 100 × 100 grid. Values saturate at −60 and 0 dB. Ties round to even.
func EncodeBands(db [3]float64) (ID, error) {
	var id ID
	for i, v := range db {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("million: band %d must be finite", i)
		}
		bin := math.RoundToEven((min(0, max(-60, v)) + 60) * (99.0 / 60))
		id = id*100 + ID(bin)
	}
	return id, nil
}

// Bands recovers the quantized relative energies represented by a glyph.
func (id ID) Bands() ([3]float64, error) {
	if id >= Count {
		return [3]float64{}, fmt.Errorf("million: invalid spectral glyph %d", id)
	}
	return [3]float64{
		float64(id/10000)*(60.0/99) - 60,
		float64(id/100%100)*(60.0/99) - 60,
		float64(id%100)*(60.0/99) - 60,
	}, nil
}
