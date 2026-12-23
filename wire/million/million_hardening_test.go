package million_test

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/fari/wire/picture"
	"github.com/WillBeebe/fari/wire/spectral"
)

func TestSchemaDigestAndBundleDigestForSchema(t *testing.T) {
	// Exact schema bytes match the pinned spectral and picture bundles unchanged.
	gotSpectral, err := million.BundleDigestForSchema([]byte(spectral.Schema()))
	if err != nil {
		t.Fatalf("BundleDigestForSchema(spectral.Schema) failed: %v", err)
	}
	if gotSpectral != spectral.Bundle {
		t.Fatalf("BundleDigestForSchema(spectral.Schema) = %q, want %q", gotSpectral, spectral.Bundle)
	}

	gotPicture, err := million.BundleDigestForSchema([]byte(picture.Schema()))
	if err != nil {
		t.Fatalf("BundleDigestForSchema(picture.Schema) failed: %v", err)
	}
	if gotPicture != picture.Bundle {
		t.Fatalf("BundleDigestForSchema(picture.Schema) = %q, want %q", gotPicture, picture.Bundle)
	}

	// Parity with explicit SHA-256 + BundleDigest on arbitrary canonical schema bytes.
	customSchema := []byte("{\"schema\":\"example/custom/v1\",\"profile\":\"fari/million8/v1\"}\n")
	wantSchemaHex := sha256.Sum256(customSchema)
	gotSchemaHex, err := million.SchemaDigest(customSchema)
	if err != nil {
		t.Fatalf("SchemaDigest(customSchema) failed: %v", err)
	}
	if gotSchemaHex != hex.EncodeToString(wantSchemaHex[:]) {
		t.Fatalf("SchemaDigest(customSchema) = %q, want %q", gotSchemaHex, hex.EncodeToString(wantSchemaHex[:]))
	}
	wantCustomBundle, err := million.BundleDigest(gotSchemaHex)
	if err != nil {
		t.Fatalf("BundleDigest(gotSchemaHex) failed: %v", err)
	}
	gotCustomBundle, err := million.BundleDigestForSchema(customSchema)
	if err != nil {
		t.Fatalf("BundleDigestForSchema(customSchema) failed: %v", err)
	}
	if gotCustomBundle != wantCustomBundle {
		t.Fatalf("BundleDigestForSchema(customSchema) = %q, want %q", gotCustomBundle, wantCustomBundle)
	}

	// Reject empty schema bytes and the bare Profile string (preventing Item D confusion).
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{name: "nil", raw: nil},
		{name: "empty", raw: []byte{}},
		{name: "bare_profile", raw: []byte(million.Profile)},
	} {
		if got, err := million.SchemaDigest(tc.raw); err == nil {
			t.Errorf("SchemaDigest(%s) = %q, nil; want error", tc.name, got)
		}
		if got, err := million.BundleDigestForSchema(tc.raw); err == nil {
			t.Errorf("BundleDigestForSchema(%s) = %q, nil; want error", tc.name, got)
		}
	}

	// Existing BundleDigest(Profile) continues to fail closed unchanged.
	if got, err := million.BundleDigest(million.Profile); err == nil {
		t.Errorf("BundleDigest(Profile) = %q, nil; want error", got)
	}
}

func TestTypedSpectralHelpersPreserveLegacySemantics(t *testing.T) {
	// Ties-to-even rounding and clamping match spectral-v1.json and legacy EncodeBands.
	cases := []struct {
		db   [3]float64
		want million.SpectralID
	}{
		{db: [3]float64{-61, -71, -81}, want: 0},
		{db: [3]float64{1, 2, 3}, want: 999999},
		{db: [3]float64{0, -60, -60}, want: 990000},
		{db: [3]float64{-60, 0, -60}, want: 9900},
		{db: [3]float64{-60, -60, 0}, want: 99},
		// Exact half bins: 16.5->16, 49.5->50, 82.5->82 (ties to even).
		{db: [3]float64{-50, -30, -10}, want: 165082},
		{db: [3]float64{-40, -20, 0}, want: 336699},
	}
	for _, tc := range cases {
		got, err := million.EncodeSpectralBands(tc.db)
		if err != nil || got != tc.want {
			t.Fatalf("EncodeSpectralBands(%v) = (%d, %v), want (%d, nil)", tc.db, got, err, tc.want)
		}
		legacy, err := million.EncodeBands(tc.db)
		if err != nil || legacy != got.ID() {
			t.Fatalf("EncodeBands(%v) = (%d, %v), want %d", tc.db, legacy, err, got.ID())
		}
		decoded, err := got.Bands()
		if err != nil {
			t.Fatalf("SpectralID(%d).Bands() failed: %v", got, err)
		}
		legacyDecoded, err := legacy.Bands()
		if err != nil || legacyDecoded != decoded {
			t.Fatalf("ID(%d).Bands() = (%v, %v), want (%v, nil)", legacy, legacyDecoded, err, decoded)
		}
		reencoded, err := million.EncodeSpectralBands(decoded)
		if err != nil || reencoded != got {
			t.Fatalf("EncodeSpectralBands(roundtrip %d) = (%d, %v), want (%d, nil)", got, reencoded, err, got)
		}
	}

	// Spectral word encode/decode round-trip and error rejection.
	var groups [million.Lanes][3]float64
	for i := range groups {
		groups[i] = [3]float64{-50 + float64(i), -30, -10 + float64(i)}
	}
	w, err := million.EncodeSpectralWord(groups)
	if err != nil {
		t.Fatalf("EncodeSpectralWord() failed: %v", err)
	}
	back, err := million.DecodeSpectralWord(w)
	if err != nil {
		t.Fatalf("DecodeSpectralWord() failed: %v", err)
	}
	w2, err := million.EncodeSpectralWord(back)
	if err != nil || w2 != w {
		t.Fatalf("EncodeSpectralWord(DecodeSpectralWord) = (%v, %v), want (%v, nil)", w2, err, w)
	}

	// Reject non-finite values and reserved IDs cleanly without partial return.
	badGroups := groups
	badGroups[7][2] = math.NaN()
	if gotW, err := million.EncodeSpectralWord(badGroups); err == nil || gotW != (million.Word{}) {
		t.Fatalf("EncodeSpectralWord(NaN in lane 7) = (%v, %v), want zero Word and error", gotW, err)
	}
	badWord := w
	badWord[7] = million.Count
	if gotG, err := million.DecodeSpectralWord(badWord); err == nil || gotG != ([million.Lanes][3]float64{}) {
		t.Fatalf("DecodeSpectralWord(Count in lane 7) = (%v, %v), want zero groups and error", gotG, err)
	}
}

func TestTypedPictureHelpersRoundTiesUp(t *testing.T) {
	const scale = float64(million.Count - 1) // 999999

	// Verify exact ties round UP (differing from spectral ties-to-even at even+0.5).
	// Note: 2.5/999999 and 4.5/999999 satisfy v*999999 == 2.5 and 4.5 exactly in float64,
	// whereas 0.5/999999 rounds down below 0.5 in IEEE-754 binary64 (~0.49999999999999994).
	cases := []struct {
		name string
		v    float64
		want million.PictureID
	}{
		{name: "clamp_negative", v: -0.25, want: 0},
		{name: "neg_zero", v: math.Copysign(0, -1), want: 0},
		{name: "zero", v: 0, want: 0},
		{name: "below_half_step", v: math.Nextafter(0.5, 0) / scale, want: 0},
		{name: "tie_1_5_rounds_up", v: 1.5 / scale, want: 2},
		{name: "tie_2_5_rounds_up_not_even", v: 2.5 / scale, want: 3},
		{name: "tie_4_5_rounds_up_not_even", v: 4.5 / scale, want: 5},
		{name: "exact_half", v: 0.5, want: 500000},
		{name: "one", v: 1, want: 999999},
		{name: "clamp_above_one", v: 1.5, want: 999999},
	}
	for _, tc := range cases {
		got, err := million.EncodePictureLane(tc.v)
		if err != nil || got != tc.want {
			t.Errorf("EncodePictureLane(%s: %.17g) = (%d, %v), want (%d, nil)", tc.name, tc.v, got, err, tc.want)
		}
	}

	// Confirm 2.5/999999 and 4.5/999999 land on exact even+0.5 ties in float64,
	// proving PictureID rounds ties up (3, 5) unlike spectral ties-to-even (2, 4).
	for _, half := range []float64{2.5, 4.5} {
		v := half / scale
		scaled := v * scale
		if scaled != half || math.RoundToEven(scaled) == math.Round(scaled) {
			t.Fatalf("expected scaled %v (from %v/%v) to equal exact even+0.5 tie where Round != RoundToEven", scaled, half, scale)
		}
	}

	// Exact round-trip across boundary PictureID values.
	for _, pid := range []million.PictureID{0, 1, 2, 3, 63, 64, 499999, 500000, 999998, 999999} {
		val, err := pid.Value()
		if err != nil {
			t.Fatalf("PictureID(%d).Value() failed: %v", pid, err)
		}
		if val < 0 || val > 1 {
			t.Fatalf("PictureID(%d).Value() = %v, want in [0, 1]", pid, val)
		}
		back, err := million.EncodePictureLane(val)
		if err != nil || back != pid {
			t.Fatalf("EncodePictureLane(PictureID(%d).Value()=%v) = (%d, %v), want (%d, nil)", pid, val, back, err, pid)
		}
	}

	// Reject non-finite values and out-of-range PictureIDs.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got, err := million.EncodePictureLane(bad); err == nil {
			t.Errorf("EncodePictureLane(%v) = %d, nil; want error", bad, got)
		}
	}
	for _, bad := range []million.PictureID{million.Count, 1048575, ^million.PictureID(0)} {
		if got, err := bad.Value(); err == nil {
			t.Errorf("PictureID(%d).Value() = %v, nil; want error", bad, got)
		}
	}

	// Whole-word picture helpers: atomic round-trip and no partial return on lane error.
	lanes := [million.Lanes]float64{0, 1.5 / scale, 2.5 / scale, 4.5 / scale, 0.5, 0.75, 0.999999, 1}
	pw, err := million.EncodePictureWord(lanes)
	if err != nil {
		t.Fatalf("EncodePictureWord() failed: %v", err)
	}
	wantWord := million.Word{0, 2, 3, 5, 500000, 749999, 999998, 999999}
	if pw != wantWord {
		t.Fatalf("EncodePictureWord() = %v, want %v", pw, wantWord)
	}
	decodedLanes, err := million.DecodePictureWord(pw)
	if err != nil {
		t.Fatalf("DecodePictureWord() failed: %v", err)
	}
	pw2, err := million.EncodePictureWord(decodedLanes)
	if err != nil || pw2 != pw {
		t.Fatalf("EncodePictureWord(DecodePictureWord) = (%v, %v), want (%v, nil)", pw2, err, pw)
	}

	badLanes := lanes
	badLanes[7] = math.Inf(1)
	if gotW, err := million.EncodePictureWord(badLanes); err == nil || gotW != (million.Word{}) {
		t.Fatalf("EncodePictureWord(+Inf in lane 7) = (%v, %v), want zero Word and error", gotW, err)
	}
	badPW := pw
	badPW[7] = million.Count
	if gotL, err := million.DecodePictureWord(badPW); err == nil || gotL != ([million.Lanes]float64{}) {
		t.Fatalf("DecodePictureWord(Count in lane 7) = (%v, %v), want zero lanes and error", gotL, err)
	}
}
