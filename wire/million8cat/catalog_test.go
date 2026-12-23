package million8cat_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/million8cat"
)

func TestCatalogSchemasAndImmutability(t *testing.T) {
	if _, ok := million8cat.LookupCatalog("unknown"); ok {
		t.Fatal("LookupCatalog accepted unknown catalog")
	}
	if _, ok := million8cat.LookupSchema("Unknown"); ok {
		t.Fatal("LookupSchema accepted unknown schema")
	}

	cat, ok := million8cat.LookupCatalog(million8cat.CatalogID)
	if !ok || cat == nil {
		t.Fatal("missing catena8_v1 catalog")
	}
	if cat.ID != million8cat.CatalogID || cat.Profile != million8cat.Profile {
		t.Fatalf("catalog header = %q / %q", cat.ID, cat.Profile)
	}

	wantOrder := []string{
		million8cat.SchemaRaw,
		million8cat.SchemaDialogueBytes1,
		million8cat.SchemaRoutingBytes1,
		million8cat.SchemaCaptionsBytes1,
		million8cat.SchemaAudioCausal1,
		million8cat.SchemaNoiseCausal1,
		million8cat.SchemaVideoTiles1,
		million8cat.SchemaMotion1,
		million8cat.SchemaStillTiles1,
		million8cat.SchemaSpectralCenteredV1,
		million8cat.SchemaPictureTilesV1,
	}
	if !slices.Equal(cat.Order, wantOrder) {
		t.Fatalf("Catalog.Order = %v, want %v", cat.Order, wantOrder)
	}
	if len(cat.Schemas) != 11 {
		t.Fatalf("len(cat.Schemas) = %d, want 11", len(cat.Schemas))
	}

	seenSchemaDigests := make(map[string]string, 11)
	seenBundleDigests := make(map[string]string, 11)

	for _, id := range wantOrder {
		s, ok := million8cat.LookupSchema(id)
		if !ok || s == nil {
			t.Fatalf("LookupSchema(%q) missing", id)
		}
		if s.ID != id {
			t.Fatalf("Schema.ID = %q, want %q", s.ID, id)
		}
		if !strings.HasSuffix(s.CanonicalJSON, "\n") {
			t.Fatalf("%s CanonicalJSON does not end with newline", id)
		}
		if !json.Valid([]byte(s.CanonicalJSON)) {
			t.Fatalf("%s CanonicalJSON is not valid JSON", id)
		}
		sum := sha256.Sum256([]byte(s.CanonicalJSON))
		wantSchemaDigest := hex.EncodeToString(sum[:])
		if s.SchemaDigest != wantSchemaDigest {
			t.Fatalf("%s SchemaDigest = %s, want %s", id, s.SchemaDigest, wantSchemaDigest)
		}
		wantBundle, err := million8cat.BundleDigest(wantSchemaDigest)
		if err != nil {
			t.Fatalf("%s BundleDigest: %v", id, err)
		}
		if s.BundleDigest != wantBundle || s.BundleDigest != million8cat.BundleDigestOf([]byte(s.CanonicalJSON)) {
			t.Fatalf("%s BundleDigest = %s, want %s", id, s.BundleDigest, wantBundle)
		}
		if prev, dup := seenSchemaDigests[s.SchemaDigest]; dup {
			t.Fatalf("duplicate SchemaDigest between %s and %s", prev, id)
		}
		if prev, dup := seenBundleDigests[s.BundleDigest]; dup {
			t.Fatalf("duplicate BundleDigest between %s and %s", prev, id)
		}
		seenSchemaDigests[s.SchemaDigest] = id
		seenBundleDigests[s.BundleDigest] = id
	}

	// Verify immutability: mutating returned Catalog and Schema clones does not affect registry.
	cat.ID = "corrupted"
	cat.Order[0] = "corrupted"
	cat.Schemas[million8cat.SchemaNoiseCausal1].Features[0].Name = "corrupted"
	delete(cat.Schemas, million8cat.SchemaRaw)

	freshCat, ok := million8cat.LookupCatalog(million8cat.CatalogID)
	if !ok || freshCat.ID != million8cat.CatalogID || freshCat.Order[0] != million8cat.SchemaRaw {
		t.Fatal("catalog mutation leaked into registry")
	}
	if _, ok := freshCat.Schemas[million8cat.SchemaRaw]; !ok {
		t.Fatal("schema deletion leaked into registry")
	}
	freshNoise, _ := million8cat.LookupSchema(million8cat.SchemaNoiseCausal1)
	if freshNoise.Features[0].Name != "rms" {
		t.Fatalf("feature mutation leaked: got %q", freshNoise.Features[0].Name)
	}
	freshNoise.Features[0].Name = "mutated_again"
	freshNoise2, _ := million8cat.LookupSchema(million8cat.SchemaNoiseCausal1)
	if freshNoise2.Features[0].Name != "rms" {
		t.Fatalf("LookupSchema did not clone Features slice")
	}
}

func TestLegacyBundlePinParity(t *testing.T) {
	const (
		wantSpectralBundle = "f4610d135203c8d3c254a30449d5ec1fe024e156216c08319954a0abd29431ac"
		wantPictureBundle  = "08636f50511e885fe226b169b2f21032fc60390ad391e1cef9c61265cb06412b"
	)

	specBytes, err := os.ReadFile("../spectral/spectral-v1.json")
	if err != nil {
		t.Fatalf("read spectral-v1.json: %v", err)
	}
	picBytes, err := os.ReadFile("../picture/picture-v1.json")
	if err != nil {
		t.Fatalf("read picture-v1.json: %v", err)
	}

	specSchema, ok := million8cat.LookupSchema(million8cat.SchemaSpectralCenteredV1)
	if !ok {
		t.Fatal("missing SpectralCenteredV1")
	}
	if specSchema.CanonicalJSON != string(specBytes) {
		t.Fatal("SpectralCenteredV1 CanonicalJSON differs from wire/spectral/spectral-v1.json")
	}
	if specSchema.BundleDigest != wantSpectralBundle {
		t.Fatalf("SpectralCenteredV1 BundleDigest = %s, want %s", specSchema.BundleDigest, wantSpectralBundle)
	}
	if specSchema.Domain != 3 || specSchema.BandCount != 24 || specSchema.Timing != million8cat.TimingCentered || specSchema.LookaheadFrames != 1024 {
		t.Fatalf("SpectralCenteredV1 metadata mismatch: %+v", specSchema)
	}

	picSchema, ok := million8cat.LookupSchema(million8cat.SchemaPictureTilesV1)
	if !ok {
		t.Fatal("missing PictureTilesV1")
	}
	if picSchema.CanonicalJSON != string(picBytes) {
		t.Fatal("PictureTilesV1 CanonicalJSON differs from wire/picture/picture-v1.json")
	}
	if picSchema.BundleDigest != wantPictureBundle {
		t.Fatalf("PictureTilesV1 BundleDigest = %s, want %s", picSchema.BundleDigest, wantPictureBundle)
	}
	if picSchema.Domain != 5 || picSchema.MinWords != 144 || picSchema.MaxWords != 144 || picSchema.GridCols != 16 || picSchema.GridRows != 9 || picSchema.Timing != million8cat.TimingFrame {
		t.Fatalf("PictureTilesV1 metadata mismatch: %+v", picSchema)
	}
}

func TestValidParentJoinMatrix(t *testing.T) {
	cat, _ := million8cat.LookupCatalog(million8cat.CatalogID)
	for _, left := range cat.Order {
		for _, right := range cat.Order {
			want := (left == million8cat.SchemaNoiseCausal1 && right == million8cat.SchemaAudioCausal1) ||
				(left == million8cat.SchemaMotion1 && right == million8cat.SchemaVideoTiles1)
			if got := million8cat.ValidParentJoin(left, right); got != want {
				t.Errorf("ValidParentJoin(%q, %q) = %v, want %v", left, right, got, want)
			}
		}
	}
	if million8cat.ValidParentJoin("Unknown", million8cat.SchemaAudioCausal1) {
		t.Error("ValidParentJoin accepted unknown left schema")
	}
}

func TestResolveAndExtractBandBin(t *testing.T) {
	// Construct a Word where each band b in 0..23 has distinct bin value (b*4 + 3) in 0..99.
	var w million8cat.Word
	for lane := range million8cat.Lanes {
		b0 := uint32(lane*3*4 + 3)
		b1 := uint32((lane*3+1)*4 + 3)
		b2 := uint32((lane*3+2)*4 + 3)
		w[lane] = million8cat.ID(10000*b0 + 100*b1 + b2)
	}

	for _, schemaID := range []string{million8cat.SchemaAudioCausal1, million8cat.SchemaSpectralCenteredV1} {
		s, ok := million8cat.LookupSchema(schemaID)
		if !ok {
			t.Fatalf("missing %s", schemaID)
		}
		for band := range 24 {
			lane, div, err := million8cat.ResolveBandBin(s, uint64(band))
			if err != nil {
				t.Fatalf("ResolveBandBin(%s, %d): %v", schemaID, band, err)
			}
			wantLane := band / 3
			wantDiv := [3]uint32{10000, 100, 1}[band%3]
			if lane != wantLane || div != wantDiv {
				t.Fatalf("ResolveBandBin(%s, %d) = (%d,%d), want (%d,%d)", schemaID, band, lane, div, wantLane, wantDiv)
			}
			got, err := million8cat.ExtractBandBin(w, band)
			wantVal := uint32(band*4 + 3)
			if err != nil || got != wantVal {
				t.Fatalf("ExtractBandBin(band=%d) = %d, %v; want %d", band, got, err, wantVal)
			}
			// Verify formula consistency with ResolveBandBin.
			if (uint32(w[lane])/div)%100 != got {
				t.Fatalf("ResolveBandBin formula disagrees with ExtractBandBin on band %d", band)
			}
		}
		if _, _, err := million8cat.ResolveBandBin(s, 24); err == nil {
			t.Errorf("ResolveBandBin(%s, 24) accepted out-of-range band", schemaID)
		}
	}

	// Boundary values 0 and 99.
	zeroMax := million8cat.Word{0, 999999}
	for band := 0; band < 3; band++ {
		if v, err := million8cat.ExtractBandBin(zeroMax, band); err != nil || v != 0 {
			t.Fatalf("band %d of 000000 = %d, %v", band, v, err)
		}
	}
	for band := 3; band < 6; band++ {
		if v, err := million8cat.ExtractBandBin(zeroMax, band); err != nil || v != 99 {
			t.Fatalf("band %d of 999999 = %d, %v", band, v, err)
		}
	}

	// Reject non-spectral schemas, nil schema, out-of-range bands, and reserved IDs in unused lanes.
	if _, _, err := million8cat.ResolveBandBin(nil, 0); err == nil {
		t.Error("ResolveBandBin accepted nil schema")
	}
	for _, nonSpec := range []string{million8cat.SchemaRaw, million8cat.SchemaNoiseCausal1, million8cat.SchemaVideoTiles1, million8cat.SchemaDialogueBytes1} {
		s, _ := million8cat.LookupSchema(nonSpec)
		if _, _, err := million8cat.ResolveBandBin(s, 0); err == nil {
			t.Errorf("ResolveBandBin accepted non-spectral schema %s", nonSpec)
		}
	}
	for _, badBand := range []int{-1, 24, 100} {
		if _, err := million8cat.ExtractBandBin(w, badBand); err == nil {
			t.Errorf("ExtractBandBin accepted band %d", badBand)
		}
	}
	corrupt := w
	corrupt[7] = million8cat.Count // Unused lane when reading band 0.
	if _, err := million8cat.ExtractBandBin(corrupt, 0); err == nil {
		t.Error("ExtractBandBin accepted reserved ID in unused lane")
	}
}

func TestResolveAndExtractFeature(t *testing.T) {
	cases := []struct {
		schemaID string
		fields   []string
	}{
		{
			schemaID: million8cat.SchemaNoiseCausal1,
			fields:   []string{"rms", "peak", "stereo_side", "first_diff", "second_diff", "sign_change", "near_rail", "quiet_floor"},
		},
		{
			schemaID: million8cat.SchemaMotion1,
			fields:   []string{"mean_luma", "luma_std2", "dark_fraction", "highlight_fraction", "mean_abs_diff", "moved_fraction", "positive_diff", "negative_diff"},
		},
	}

	w := million8cat.Word{111, 222, 333, 444, 555, 666, 777, 999999}
	for _, tc := range cases {
		s, ok := million8cat.LookupSchema(tc.schemaID)
		if !ok {
			t.Fatalf("missing %s", tc.schemaID)
		}
		for wantLane, field := range tc.fields {
			lane, spec, err := million8cat.ResolveFeature(s, field)
			if err != nil {
				t.Fatalf("ResolveFeature(%s, %s): %v", tc.schemaID, field, err)
			}
			if lane != wantLane || spec.Name != field || spec.Lane != wantLane || spec.Unit != "level_code" || spec.Lower != 0 || spec.Upper != 999999 || spec.Rounding != million8cat.RoundingHalfUp {
				t.Fatalf("ResolveFeature(%s, %s) = lane %d, spec %+v", tc.schemaID, field, lane, spec)
			}
			val, err := million8cat.ExtractFeature(w, tc.schemaID, field)
			if err != nil || val != uint32(w[wantLane]) {
				t.Fatalf("ExtractFeature(%s, %s) = %d, %v; want %d", tc.schemaID, field, val, err, w[wantLane])
			}
		}
		if _, _, err := million8cat.ResolveFeature(s, "nonexistent"); err == nil {
			t.Errorf("ResolveFeature(%s) accepted unknown field", tc.schemaID)
		}
		if _, err := million8cat.ExtractFeature(w, tc.schemaID, "nonexistent"); err == nil {
			t.Errorf("ExtractFeature(%s) accepted unknown field", tc.schemaID)
		}
	}

	// Reject nil, unknown, tile, spectral, text, raw schemas.
	if _, _, err := million8cat.ResolveFeature(nil, "rms"); err == nil {
		t.Error("ResolveFeature accepted nil schema")
	}
	for _, nonFeat := range []string{million8cat.SchemaRaw, million8cat.SchemaAudioCausal1, million8cat.SchemaVideoTiles1, million8cat.SchemaStillTiles1, million8cat.SchemaPictureTilesV1, million8cat.SchemaDialogueBytes1} {
		s, _ := million8cat.LookupSchema(nonFeat)
		if _, _, err := million8cat.ResolveFeature(s, "shadow"); err == nil {
			t.Errorf("ResolveFeature accepted non-1-word feature schema %s", nonFeat)
		}
	}
	if _, err := million8cat.ExtractFeature(w, "Unknown", "rms"); err == nil {
		t.Error("ExtractFeature accepted unknown schema")
	}

	// Reserved ID in unused lane must be rejected.
	bad := w
	bad[7] = million8cat.Count
	if _, err := million8cat.ExtractFeature(bad, million8cat.SchemaNoiseCausal1, "rms"); err == nil {
		t.Error("ExtractFeature accepted reserved ID in unused lane")
	}
}

func TestResolveAndExtractTile(t *testing.T) {
	tileFields := []string{"shadow", "highlight", "edge", "flatness", "texture", "isolated_detail", "chroma", "motion"}

	words := make([]million8cat.Word, 144)
	for y := range 9 {
		for x := range 16 {
			idx := y*16 + x
			for lane := range 8 {
				words[idx][lane] = million8cat.ID(idx*1000 + lane)
			}
		}
	}

	tileSchemas := []string{million8cat.SchemaVideoTiles1, million8cat.SchemaStillTiles1, million8cat.SchemaPictureTilesV1}
	coords := [][2]int{{0, 0}, {15, 0}, {0, 8}, {15, 8}, {7, 4}}

	for _, schemaID := range tileSchemas {
		s, ok := million8cat.LookupSchema(schemaID)
		if !ok {
			t.Fatalf("missing %s", schemaID)
		}
		for _, xy := range coords {
			x, y := xy[0], xy[1]
			wantWordIdx := y*16 + x
			for wantLane, field := range tileFields {
				wordIdx, lane, flatID, spec, err := million8cat.ResolveTile(s, uint64(x), uint64(y), field)
				if err != nil {
					t.Fatalf("ResolveTile(%s, %d,%d, %s): %v", schemaID, x, y, field, err)
				}
				wantFlat := wantWordIdx*8 + wantLane
				if wordIdx != wantWordIdx || lane != wantLane || flatID != wantFlat || spec.Name != field || spec.Upper != 999999 {
					t.Fatalf("ResolveTile(%s, %d,%d, %s) = (%d,%d,%d,%+v)", schemaID, x, y, field, wordIdx, lane, flatID, spec)
				}
				got, err := million8cat.ExtractTile(words, schemaID, x, y, field)
				wantVal := uint32(wantWordIdx*1000 + wantLane)
				if err != nil || got != wantVal {
					t.Fatalf("ExtractTile(%s, %d,%d, %s) = %d, %v; want %d", schemaID, x, y, field, got, err, wantVal)
				}
			}
		}

		// Out-of-bounds coordinates and bad field names.
		if _, _, _, _, err := million8cat.ResolveTile(s, 16, 0, "shadow"); err == nil {
			t.Errorf("%s accepted x=16", schemaID)
		}
		if _, _, _, _, err := million8cat.ResolveTile(s, 0, 9, "shadow"); err == nil {
			t.Errorf("%s accepted y=9", schemaID)
		}
		if _, _, _, _, err := million8cat.ResolveTile(s, 0, 0, "isolated detail"); err == nil {
			t.Errorf("%s accepted space-separated feature name", schemaID)
		}
		if _, err := million8cat.ExtractTile(words, schemaID, -1, 0, "shadow"); err == nil {
			t.Errorf("%s accepted negative x", schemaID)
		}
		if _, err := million8cat.ExtractTile(words, schemaID, 0, -1, "shadow"); err == nil {
			t.Errorf("%s accepted negative y", schemaID)
		}
	}

	// Reject wrong word count.
	for _, n := range []int{0, 1, 143, 145} {
		if _, err := million8cat.ExtractTile(make([]million8cat.Word, n), million8cat.SchemaVideoTiles1, 0, 0, "shadow"); err == nil {
			t.Errorf("ExtractTile accepted %d words", n)
		}
	}

	// Reject non-tile schemas and nil schema.
	if _, _, _, _, err := million8cat.ResolveTile(nil, 0, 0, "shadow"); err == nil {
		t.Error("ResolveTile accepted nil schema")
	}
	for _, nonTile := range []string{million8cat.SchemaMotion1, million8cat.SchemaAudioCausal1, million8cat.SchemaRaw, million8cat.SchemaDialogueBytes1} {
		s, _ := million8cat.LookupSchema(nonTile)
		if _, _, _, _, err := million8cat.ResolveTile(s, 0, 0, "shadow"); err == nil {
			t.Errorf("ResolveTile accepted non-tile schema %s", nonTile)
		}
	}

	// CRITICAL INVARIANT: ExtractTile MUST validate ALL 144 words, even unused tiles!
	corruptLast := append([]million8cat.Word(nil), words...)
	corruptLast[143][7] = million8cat.Count
	if _, err := million8cat.ExtractTile(corruptLast, million8cat.SchemaVideoTiles1, 0, 0, "shadow"); err == nil {
		t.Fatal("ExtractTile failed to reject reserved ID in unused tile 143")
	}
	corruptFirst := append([]million8cat.Word(nil), words...)
	corruptFirst[0][0] = million8cat.Count
	if _, err := million8cat.ExtractTile(corruptFirst, million8cat.SchemaStillTiles1, 15, 8, "motion"); err == nil {
		t.Fatal("ExtractTile failed to reject reserved ID in unused tile 0")
	}
}
