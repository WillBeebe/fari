package million_test

import (
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/million"
)

func TestAllBandIDs(t *testing.T) {
	for id := million.ID(0); id < million.Count; id++ {
		db, err := id.Bands()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := million.EncodeBands(db); err != nil || got != id {
			t.Fatalf("band round trip %d via %v: %d, %v", id, db, got, err)
		}
	}
}

func TestBandVectors(t *testing.T) {
	for db, want := range map[[3]float64]million.ID{
		{-61, -71, -81}: 0, {1, 2, 3}: 999999,
		{0, -60, -60}: 990000, {-60, 0, -60}: 9900, {-60, -60, 0}: 99,
		// 16.5 goes to 16, 49.5 goes to 50, 82.5 goes to 82.
		{-50, -30, -10}: 165082,
		{-40, -20, 0}:   336699,
	} {
		if got, err := million.EncodeBands(db); err != nil || got != want {
			t.Fatalf("EncodeBands(%v) = %d, %v; want %d", db, got, err, want)
		}
	}
	for _, v := range []float64{math.NaN(), math.Inf(-1), math.Inf(1)} {
		for j := range 3 {
			var x [3]float64
			x[j] = v
			if _, err := million.EncodeBands(x); err == nil {
				t.Errorf("accepted %v", x)
			}
		}
	}
	for _, id := range []million.ID{million.Count, 1048575, ^million.ID(0)} {
		if _, err := id.Bands(); err == nil {
			t.Errorf("accepted %d", id)
		}
	}
}
