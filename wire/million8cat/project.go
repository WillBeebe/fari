package million8cat

import "fmt"

// ResolveBandBin maps a 0..23 spectral band index on a 24-band spectral schema
// (AudioCausal1, SpectralCenteredV1) to its word lane (0..7) and decimal
// divisor (10000, 100, or 1).
func ResolveBandBin(s *Schema, band uint64) (lane int, div uint32, err error) {
	if s == nil {
		return 0, 0, fmt.Errorf("million8cat: nil schema for band resolution")
	}
	if s.Family != "spectral" || s.BandCount != 24 || s.MinWords != 1 || s.MaxWords != 1 {
		return 0, 0, fmt.Errorf("million8cat: schema %q is not a 24-band spectral schema", s.ID)
	}
	if band >= uint64(s.BandCount) {
		return 0, 0, fmt.Errorf("million8cat: band %d outside 0..%d", band, s.BandCount-1)
	}
	lane = int(band / 3)
	switch band % 3 {
	case 0:
		div = 10000
	case 1:
		div = 100
	default:
		div = 1
	}
	return lane, div, nil
}

// ResolveFeature resolves a named lane on a fixed 1-word feature schema
// (NoiseCausal1, Motion1).
func ResolveFeature(s *Schema, field string) (lane int, spec FeatureSpec, err error) {
	if s == nil {
		return 0, FeatureSpec{}, fmt.Errorf("million8cat: nil schema for feature resolution")
	}
	if !s.FixedWords || s.MinWords != 1 || s.MaxWords != 1 || len(s.Features) == 0 {
		return 0, FeatureSpec{}, fmt.Errorf("million8cat: schema %q is not a 1-word feature schema", s.ID)
	}
	for _, f := range s.Features {
		if f.Name == field {
			if f.Lane < 0 || f.Lane >= Lanes {
				return 0, FeatureSpec{}, fmt.Errorf("million8cat: schema %q feature %q has invalid lane %d", s.ID, field, f.Lane)
			}
			return f.Lane, f, nil
		}
	}
	return 0, FeatureSpec{}, fmt.Errorf("million8cat: unknown feature %q on schema %q", field, s.ID)
}

// ResolveTile resolves tile coordinates (x in 0..15, y in 0..8) and a named
// tile feature on a 16x9 tile schema (VideoTiles1, StillTiles1, PictureTilesV1)
// to row-major wordIdx, lane, flatID (wordIdx*8 + lane), and FeatureSpec.
func ResolveTile(s *Schema, x, y uint64, field string) (wordIdx, lane, flatID int, spec FeatureSpec, err error) {
	if s == nil {
		return 0, 0, 0, FeatureSpec{}, fmt.Errorf("million8cat: nil schema for tile resolution")
	}
	if s.Family != "tiles" || s.GridCols != 16 || s.GridRows != 9 || s.MinWords != MaxWindowWords || s.MaxWords != MaxWindowWords || len(s.Features) == 0 {
		return 0, 0, 0, FeatureSpec{}, fmt.Errorf("million8cat: schema %q is not a 16x9 tile schema", s.ID)
	}
	if x >= uint64(s.GridCols) || y >= uint64(s.GridRows) {
		return 0, 0, 0, FeatureSpec{}, fmt.Errorf("million8cat: tile (%d,%d) outside %dx%d grid", x, y, s.GridCols, s.GridRows)
	}
	for _, f := range s.Features {
		if f.Name == field {
			if f.Lane < 0 || f.Lane >= Lanes {
				return 0, 0, 0, FeatureSpec{}, fmt.Errorf("million8cat: schema %q tile feature %q has invalid lane %d", s.ID, field, f.Lane)
			}
			wordIdx = int(y)*s.GridCols + int(x)
			lane = f.Lane
			flatID = wordIdx*Lanes + lane
			return wordIdx, lane, flatID, f, nil
		}
	}
	return 0, 0, 0, FeatureSpec{}, fmt.Errorf("million8cat: unknown tile feature %q on schema %q", field, s.ID)
}

// ExtractBandBin validates w and extracts the quantized 0..99 bin value for
// spectral band 0..23.
func ExtractBandBin(w Word, band int) (uint32, error) {
	if err := w.Validate(); err != nil {
		return 0, err
	}
	if band < 0 || band >= 24 {
		return 0, fmt.Errorf("million8cat: band %d outside 0..23", band)
	}
	lane := band / 3
	var div uint32
	switch band % 3 {
	case 0:
		div = 10000
	case 1:
		div = 100
	default:
		div = 1
	}
	return (uint32(w[lane]) / div) % 100, nil
}

// ExtractFeature validates w and extracts the named feature value from a 1-word
// feature schema (NoiseCausal1, Motion1).
func ExtractFeature(w Word, schemaID, field string) (uint32, error) {
	if err := w.Validate(); err != nil {
		return 0, err
	}
	s, ok := catena8Catalog.Schemas[schemaID]
	if !ok {
		return 0, fmt.Errorf("million8cat: unknown schema %q", schemaID)
	}
	lane, _, err := ResolveFeature(s, field)
	if err != nil {
		return 0, err
	}
	return uint32(w[lane]), nil
}

// ExtractTile validates the schema, coordinates, word count (144), and ALL 144
// words (including unused tiles) before returning the requested tile feature value.
func ExtractTile(words []Word, schemaID string, x, y int, field string) (uint32, error) {
	s, ok := catena8Catalog.Schemas[schemaID]
	if !ok {
		return 0, fmt.Errorf("million8cat: unknown schema %q", schemaID)
	}
	if x < 0 || y < 0 {
		return 0, fmt.Errorf("million8cat: tile (%d,%d) coordinates must be non-negative", x, y)
	}
	wordIdx, lane, _, _, err := ResolveTile(s, uint64(x), uint64(y), field)
	if err != nil {
		return 0, err
	}
	if len(words) != s.MinWords {
		return 0, fmt.Errorf("million8cat: schema %q requires %d tile words, got %d", schemaID, s.MinWords, len(words))
	}
	for i, w := range words {
		if err := w.Validate(); err != nil {
			return 0, fmt.Errorf("million8cat: tile word %d: %w", i, err)
		}
	}
	return uint32(words[wordIdx][lane]), nil
}
