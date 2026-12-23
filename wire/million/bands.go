package million

import (
	"fmt"
	"math"
)

// EncodeBands quantizes three ordered relative energies in dB on a
// 100 × 100 × 100 grid. Values saturate at −60 and 0 dB. Ties round to even.
// Preserved for existing consumers; prefer SpectralID and EncodeSpectralBands
// for schema-typed spectral encoding, or PictureID and EncodePictureLane for
// normalized picture lanes.
func EncodeBands(db [3]float64) (ID, error) {
	sid, err := EncodeSpectralBands(db)
	if err != nil {
		return 0, err
	}
	return ID(sid), nil
}

// Bands recovers the quantized relative energies represented by a glyph.
// Preserved for existing consumers; prefer SpectralID.Bands to avoid applying
// spectral decoding to unrelated schemas.
func (id ID) Bands() ([3]float64, error) {
	return SpectralID(id).Bands()
}

// SpectralID is a schema-typed million8 glyph representing three ordered
// relative spectral band levels in [−60, 0] dB on a 100 × 100 × 100 grid
// (nearest bin, ties to even per cogitamus/spectral-24-million/v1).
type SpectralID ID

// ID returns the underlying carrier glyph ID.
func (id SpectralID) ID() ID { return ID(id) }

// EncodeSpectralBands quantizes three ordered relative spectral energies in dB
// on the 100 × 100 × 100 grid, saturating to [−60, 0] dB with ties rounded to even.
func EncodeSpectralBands(db [3]float64) (SpectralID, error) {
	var id ID
	for i, v := range db {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("million: band %d must be finite", i)
		}
		bin := math.RoundToEven((min(0, max(-60, v)) + 60) * (99.0 / 60))
		id = id*100 + ID(bin)
	}
	return SpectralID(id), nil
}

// Bands recovers the three quantized relative energies in dB represented by id.
func (id SpectralID) Bands() ([3]float64, error) {
	if ID(id) >= Count {
		return [3]float64{}, fmt.Errorf("million: invalid spectral glyph %d", id)
	}
	return [3]float64{
		float64(id/10000)*(60.0/99) - 60,
		float64(id/100%100)*(60.0/99) - 60,
		float64(id%100)*(60.0/99) - 60,
	}, nil
}

// EncodeSpectralWord quantizes all 24 spectral bands (8 ascending groups of 3)
// into one million8 Word using spectral ties-to-even rounding.
func EncodeSpectralWord(groups [Lanes][3]float64) (Word, error) {
	var w Word
	for i, g := range groups {
		sid, err := EncodeSpectralBands(g)
		if err != nil {
			return Word{}, fmt.Errorf("million: spectral group %d: %w", i, err)
		}
		w[i] = sid.ID()
	}
	return w, nil
}

// DecodeSpectralWord recovers all 24 quantized relative spectral levels in dB
// from a spectral million8 Word.
func DecodeSpectralWord(w Word) ([Lanes][3]float64, error) {
	var groups [Lanes][3]float64
	for i, raw := range w {
		g, err := SpectralID(raw).Bands()
		if err != nil {
			return [Lanes][3]float64{}, fmt.Errorf("million: spectral group %d: %w", i, err)
		}
		groups[i] = g
	}
	return groups, nil
}

// PictureID is a schema-typed million8 glyph representing one normalized
// picture control value in [0, 1] quantized across 0..999999 (nearest integer,
// exact ties rounded up per cogitamus/picture-tiles/v1).
type PictureID ID

// ID returns the underlying carrier glyph ID.
func (id PictureID) ID() ID { return ID(id) }

// EncodePictureLane quantizes one normalized picture control value in [0, 1]
// to 0..999999, saturating outside [0, 1] and rounding exact ties up.
func EncodePictureLane(v float64) (PictureID, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("million: picture lane must be finite")
	}
	clamped := min(1, max(0, v))
	// math.Round rounds half away from zero, which rounds exact ties up on [0, 1].
	return PictureID(math.Round(clamped * float64(Count-1))), nil
}

// Value recovers the normalized picture control value in [0, 1] for id.
func (id PictureID) Value() (float64, error) {
	if ID(id) >= Count {
		return 0, fmt.Errorf("million: invalid picture glyph %d", id)
	}
	return float64(id) / float64(Count-1), nil
}

// EncodePictureWord quantizes eight normalized picture tile control lanes into
// one million8 Word using picture ties-up rounding.
func EncodePictureWord(lanes [Lanes]float64) (Word, error) {
	var w Word
	for i, v := range lanes {
		pid, err := EncodePictureLane(v)
		if err != nil {
			return Word{}, fmt.Errorf("million: picture lane %d: %w", i, err)
		}
		w[i] = pid.ID()
	}
	return w, nil
}

// DecodePictureWord recovers eight normalized picture tile control lanes in
// [0, 1] from a picture million8 Word.
func DecodePictureWord(w Word) ([Lanes]float64, error) {
	var lanes [Lanes]float64
	for i, raw := range w {
		v, err := PictureID(raw).Value()
		if err != nil {
			return [Lanes]float64{}, fmt.Errorf("million: picture lane %d: %w", i, err)
		}
		lanes[i] = v
	}
	return lanes, nil
}
