package spectral_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/fari/wire/spectral"
)

const (
	frozenSpectralV1SchemaBytes  = 1061
	frozenSpectralV1SchemaSHA256 = "09e4f9ec7ad95d4a73899cf2dd534cc10b3ebee4181a71e3fc038d4bb4e0941f"
	frozenSpectralV1BundleDigest = "f4610d135203c8d3c254a30449d5ec1fe024e156216c08319954a0abd29431ac"

	centeredV1WindowFrames = 2048
	centeredV1HalfWindow   = centeredV1WindowFrames / 2 // 1024
	centeredV1HopFrames    = 512
)

type centeredV1GoldenVector struct {
	N                int
	WantCount        int
	NaivePaddedCount int
	LastHop          int
	LastCenter       int
	LastSupportStart int
	LastSupportEnd   int // exclusive, in unpadded input coordinates
	Words            []million.Word
}

var centeredV1GoldenVectors = []centeredV1GoldenVector{
	{
		N:                1,
		WantCount:        1,
		NaivePaddedCount: 1,
		LastHop:          0,
		LastCenter:       0,
		LastSupportStart: -1024,
		LastSupportEnd:   1024,
		Words: []million.Word{
			{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999},
		},
	},
	{
		N:                511,
		WantCount:        1,
		NaivePaddedCount: 2,
		LastHop:          0,
		LastCenter:       0,
		LastSupportStart: -1024,
		LastSupportEnd:   1024,
		Words: []million.Word{
			{857372, 706868, 707499, 996956, 598880, 578074, 728397, 716965},
		},
	},
	{
		N:                512,
		WantCount:        2,
		NaivePaddedCount: 2,
		LastHop:          1,
		LastCenter:       512,
		LastSupportStart: -512,
		LastSupportEnd:   1536,
		Words: []million.Word{
			{857372, 706868, 707499, 996957, 598880, 578074, 728397, 716965},
			{857372, 686667, 677399, 997159, 598880, 598074, 728397, 716965},
		},
	},
	{
		N:                1023,
		WantCount:        2,
		NaivePaddedCount: 3,
		LastHop:          1,
		LastCenter:       512,
		LastSupportStart: -512,
		LastSupportEnd:   1536,
		Words: []million.Word{
			{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865},
			{867273, 696564, 636699, 996255, 578979, 568073, 728297, 706865},
		},
	},
	{
		N:                1024,
		WantCount:        3,
		NaivePaddedCount: 3,
		LastHop:          2,
		LastCenter:       1024,
		LastSupportStart: 0,
		LastSupportEnd:   2048,
		Words: []million.Word{
			{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865},
			{867273, 686464, 636699, 996255, 588979, 568073, 718297, 706865},
			{857272, 686465, 657199, 996962, 648980, 628074, 728297, 716965},
		},
	},
	{
		N:                2048,
		WantCount:        5,
		NaivePaddedCount: 5,
		LastHop:          4,
		LastCenter:       2048,
		LastSupportStart: 1024,
		LastSupportEnd:   3072,
		Words: []million.Word{
			{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865},
			{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865},
			{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865},
			{867273, 686463, 616499, 996156, 588979, 558073, 718197, 706865},
			{857272, 686466, 677399, 996863, 668979, 588073, 728297, 716865},
		},
	},
	{
		N:                2049,
		WantCount:        5,
		NaivePaddedCount: 5,
		LastHop:          4,
		LastCenter:       2048,
		LastSupportStart: 1024,
		LastSupportEnd:   3072,
		Words: []million.Word{
			{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865},
			{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865},
			{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865},
			{867273, 686463, 616499, 996156, 588979, 558073, 718197, 706865},
			{857272, 686466, 677399, 996862, 668979, 588073, 728297, 716965},
		},
	},
	{
		N:                2559,
		WantCount:        5,
		NaivePaddedCount: 6,
		LastHop:          4,
		LastCenter:       2048,
		LastSupportStart: 1024,
		LastSupportEnd:   3072,
		Words: []million.Word{
			{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865},
			{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865},
			{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865},
			{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865},
			{867274, 686463, 606399, 996256, 578979, 558073, 718197, 706865},
		},
	},
	{
		N:                2560,
		WantCount:        6,
		NaivePaddedCount: 6,
		LastHop:          5,
		LastCenter:       2560,
		LastSupportStart: 1536,
		LastSupportEnd:   3584,
		Words: []million.Word{
			{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865},
			{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865},
			{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865},
			{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865},
			{867274, 686463, 606399, 996256, 578979, 558073, 718197, 706865},
			{857374, 686466, 657099, 997163, 648979, 578074, 728297, 716865},
		},
	},
}

func TestCenteredV1SchemaUnchanged(t *testing.T) {
	disk, err := os.ReadFile("spectral-v1.json")
	if err != nil {
		t.Fatalf("read spectral-v1.json: %v", err)
	}
	embedded := []byte(spectral.Schema())
	if !bytes.Equal(disk, embedded) {
		t.Fatal("embedded spectral.Schema() differs from on-disk spectral-v1.json")
	}
	if len(embedded) != frozenSpectralV1SchemaBytes {
		t.Fatalf("spectral-v1.json byte length = %d, want %d", len(embedded), frozenSpectralV1SchemaBytes)
	}
	gotSHA := fmt.Sprintf("%x", sha256.Sum256(embedded))
	if gotSHA != frozenSpectralV1SchemaSHA256 {
		t.Fatalf("spectral-v1.json sha256 = %s, want %s", gotSHA, frozenSpectralV1SchemaSHA256)
	}
	if spectral.Bundle != frozenSpectralV1BundleDigest {
		t.Fatalf("spectral.Bundle = %s, want %s", spectral.Bundle, frozenSpectralV1BundleDigest)
	}
	gotBundle, err := million.BundleDigest(gotSHA)
	if err != nil {
		t.Fatalf("million.BundleDigest: %v", err)
	}
	if gotBundle != frozenSpectralV1BundleDigest {
		t.Fatalf("derived bundle digest = %s, want %s", gotBundle, frozenSpectralV1BundleDigest)
	}

	var spec struct {
		Schema         string `json:"schema"`
		Profile        string `json:"profile"`
		PaddingSamples [2]int `json:"padding_samples"`
		HopSamples     int    `json:"hop_samples"`
		Count          string `json:"count"`
	}
	if err := json.Unmarshal(embedded, &spec); err != nil {
		t.Fatalf("unmarshal spectral-v1.json: %v", err)
	}
	if spec.Schema != "cogitamus/spectral-24-million/v1" {
		t.Fatalf("schema = %q, want cogitamus/spectral-24-million/v1", spec.Schema)
	}
	if spec.Profile != spectral.Profile {
		t.Fatalf("profile = %q, want %q", spec.Profile, spectral.Profile)
	}
	if spec.PaddingSamples != [2]int{1024, 1025} {
		t.Fatalf("padding_samples = %v, want [1024 1025]", spec.PaddingSamples)
	}
	if spec.HopSamples != centeredV1HopFrames {
		t.Fatalf("hop_samples = %d, want %d", spec.HopSamples, centeredV1HopFrames)
	}
	if spec.Count != "floor(unpadded_stereo_frame_count/512) + 1" {
		t.Fatalf("count = %q, want explicit v1 count formula", spec.Count)
	}
}

func TestCenteredV1CompatGoldenVectors(t *testing.T) {
	var spec struct {
		PaddingSamples [2]int `json:"padding_samples"`
		HopSamples     int    `json:"hop_samples"`
	}
	if err := json.Unmarshal([]byte(spectral.Schema()), &spec); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	leftPad, rightPad := spec.PaddingSamples[0], spec.PaddingSamples[1]
	hop := spec.HopSamples
	peers := newPeers(t)

	for _, tc := range centeredV1GoldenVectors {
		t.Run(fmt.Sprintf("N=%d", tc.N), func(t *testing.T) {
			authoritativeCount := tc.N/hop + 1
			if authoritativeCount != tc.WantCount {
				t.Fatalf("floor(%d/%d)+1 = %d, want %d", tc.N, hop, authoritativeCount, tc.WantCount)
			}
			if len(tc.Words) != tc.WantCount {
				t.Fatalf("golden words len = %d, want %d", len(tc.Words), tc.WantCount)
			}

			// Naive window count fitting inside [0, leftPad + N + rightPad).
			paddedLen := leftPad + tc.N + rightPad
			naiveCount := (paddedLen-centeredV1WindowFrames)/hop + 1
			if naiveCount != tc.NaivePaddedCount {
				t.Fatalf("naive padded count = %d, want %d", naiveCount, tc.NaivePaddedCount)
			}
			wantNaiveFormula := (tc.N+1)/hop + 1
			if naiveCount != wantNaiveFormula {
				t.Fatalf("naive padded count = %d != floor((N+1)/512)+1 = %d", naiveCount, wantNaiveFormula)
			}
			if tc.N%hop == hop-1 {
				if naiveCount != authoritativeCount+1 {
					t.Fatalf("expected +1 naive discrepancy at N=%d, got naive=%d authoritative=%d", tc.N, naiveCount, authoritativeCount)
				}
				// Verify the phantom naive hop would exceed both EOF center N and exclusive end N+1024.
				phantomCenter := authoritativeCount * hop
				phantomEnd := phantomCenter + centeredV1HalfWindow
				if phantomCenter != tc.N+1 || phantomEnd != tc.N+centeredV1HalfWindow+1 {
					t.Fatalf("phantom hop center=%d end=%d, want center=%d end=%d", phantomCenter, phantomEnd, tc.N+1, tc.N+centeredV1HalfWindow+1)
				}
			} else if naiveCount != authoritativeCount {
				t.Fatalf("unexpected naive discrepancy at N=%d: naive=%d authoritative=%d", tc.N, naiveCount, authoritativeCount)
			}

			// Verify authoritative last centered hop and exclusive support bound <= N + 1024.
			lastHop := authoritativeCount - 1
			lastCenter := lastHop * hop
			lastStart := lastCenter - centeredV1HalfWindow
			lastEnd := lastCenter + centeredV1HalfWindow
			if lastHop != tc.LastHop || lastCenter != tc.LastCenter || lastStart != tc.LastSupportStart || lastEnd != tc.LastSupportEnd {
				t.Fatalf("last hop=%d center=%d support=[%d,%d), want hop=%d center=%d support=[%d,%d)",
					lastHop, lastCenter, lastStart, lastEnd, tc.LastHop, tc.LastCenter, tc.LastSupportStart, tc.LastSupportEnd)
			}
			if lastCenter > tc.N {
				t.Fatalf("last center %d exceeds EOF %d", lastCenter, tc.N)
			}
			if lastEnd > tc.N+centeredV1HalfWindow {
				t.Fatalf("last support exclusive end %d exceeds N+1024 (%d)", lastEnd, tc.N+centeredV1HalfWindow)
			}
			if (tc.N%hop == 0) != (lastEnd == tc.N+centeredV1HalfWindow) {
				t.Fatalf("N=%d: equality lastEnd==N+1024 (%v) must hold iff N%%512==0", tc.N, lastEnd == tc.N+centeredV1HalfWindow)
			}
			// In padded coordinates [0, N+2049), the last authoritative window ends strictly before N+2049
			// (the 1025th right-padding frame is never accessed).
			lastPaddedEnd := leftPad + lastEnd
			if lastPaddedEnd > leftPad+tc.N+centeredV1HalfWindow || lastPaddedEnd >= paddedLen {
				t.Fatalf("last padded end %d accesses 1025th trailing pad sample (paddedLen=%d)", lastPaddedEnd, paddedLen)
			}

			// Verify all golden words round-trip over the unchanged v1 Bundle segment wire contract.
			tx, rx := peers.pair(t, fmt.Sprintf("centered-v1-compat-N%d", tc.N))
			for h, wantWord := range tc.Words {
				raw, err := tx.Sign(peers.a, wantWord)
				if err != nil {
					t.Fatalf("hop %d Sign: %v", h, err)
				}
				gotWord, err := rx.Open(raw)
				if err != nil {
					t.Fatalf("hop %d Open: %v", h, err)
				}
				if gotWord != wantWord {
					t.Fatalf("hop %d round-trip word = %v, want %v", h, gotWord, wantWord)
				}
			}
		})
	}
}
