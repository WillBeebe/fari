package runtime

import (
	"slices"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/media"
)

// Independent oracle: the only admissible 3 x 3 matrices are the six
// permutation matrices, with guaranteed edges (2) and no other edges.
// Try all 3^9 possibilities, including relationships that cannot be
// realized on a single timeline. Enumeration is confined to this test.
func TestAllThreeByThreeOverlaps(t *testing.T) {
	oracle := map[[9]int][]int{}
	for _, p := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		var matrix [9]int
		for i, j := range p {
			matrix[3*i+j] = 2
		}
		oracle[matrix] = p
	}
	ids := []int{0, 1, 2}
	for n := range 19683 {
		var matrix [9]int
		x := n
		for i := range matrix {
			matrix[i], x = x%3, x/3
		}
		got, ok := unique(ids, ids, func(r, l int) (bool, bool, error) {
			kind := matrix[3*r+l]
			return kind != 0, kind == 2, nil
		})
		want, valid := oracle[matrix]
		if ok != valid || !slices.Equal(got, want) {
			t.Fatalf("matrix %v yielded %v (%t), want %v (%t)", matrix, got, ok, want, valid)
		}
	}
}

func TestJoinLimit(t *testing.T) {
	ids := make([]int, 64)
	for i := range ids {
		ids[i] = i + 100
	}
	reverse := slices.Clone(ids)
	slices.Reverse(reverse)
	count := 0
	got, ok := unique(ids, reverse, func(r, l int) (bool, bool, error) { count++; return r == l, r == l, nil })
	if !ok || !slices.Equal(got, reverse) || count != 4096 {
		t.Fatal(got, ok, count)
	}
	if _, ok := unique(ids, reverse, func(int, int) (bool, bool, error) { return true, true, media.ErrClock }); ok {
		t.Fatal("accepted error")
	}
}
