package notation

import (
	"slices"
	"strings"
	"testing"
)

func TestAlphabet(t *testing.T) {
	all := []uint16{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	for _, payload := range [][]uint16{nil, all, slices.Repeat(all, 16)} {
		text := Spell(payload)
		got, err := Parse(text)
		if err != nil || !slices.Equal(got, payload) {
			t.Fatalf("%q: got %v, %v", text, got, err)
		}
	}
	for _, s := range []string{"<0>", "<16>", "<1->", "<01> ", "<1a>", "<90>", "<00><", "<say>", "<１>", "<0><01>", strings.Repeat("<00>", 257)} {
		if _, err := Parse(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
