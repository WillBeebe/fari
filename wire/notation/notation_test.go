package notation

import (
	"fmt"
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

func TestSpellFallbackAndParseBounds(t *testing.T) {
	if got := Spell(nil); got != "" {
		t.Fatalf("Spell(nil) = %q, want empty", got)
	}
	if got := Spell([]uint16{}); got != "" {
		t.Fatalf("Spell([]) = %q, want empty", got)
	}
	vals := []uint16{0, 9, 10, 15, 16, 17, 99, 100, 999, 1000, 65535}
	var want strings.Builder
	for _, v := range vals {
		fmt.Fprintf(&want, "<%02d>", v)
	}
	if got := Spell(vals); got != want.String() {
		t.Fatalf("Spell(%v) = %q, want %q", vals, got, want.String())
	}

	var buf [4]byte
	buf[0] = '<'
	buf[3] = '>'
	for b1 := range 256 {
		buf[1] = byte(b1)
		for b2 := range 256 {
			buf[2] = byte(b2)
			s := string(buf[:])
			wantValid := (b1 == '0' && b2 >= '0' && b2 <= '9') || (b1 == '1' && b2 >= '0' && b2 <= '5')
			got, err := Parse(s)
			if wantValid {
				if err != nil || len(got) != 1 || got[0] != uint16(10*(b1-'0')+b2-'0') {
					t.Fatalf("Parse(%q) = (%v, %v), want valid single symbol", s, got, err)
				}
			} else if err == nil {
				t.Fatalf("Parse(%q) unexpectedly succeeded: %v", s, got)
			}
		}
	}

	for _, tc := range []struct {
		in      string
		wantErr string
	}{
		{"<00><01><", "symbol 3"},
		{"<00><16><02>", "symbol 2"},
		{"<00>xyz", "symbol 2"},
		{strings.Repeat("<15>", 256) + "<00>", "exceeds 256 symbols"},
	} {
		if _, err := Parse(tc.in); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("Parse(%q) err = %v, want substring %q", tc.in, err, tc.wantErr)
		}
	}
}

func BenchmarkSpell(b *testing.B) {
	all := slices.Repeat([]uint16{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, 16)
	b.Run("256_glyphs", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = Spell(all)
		}
	})
	mixed := []uint16{0, 15, 16, 42, 65535}
	b.Run("fallback_ge16", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = Spell(mixed)
		}
	})
	all64 := make([]uint16, 256)
	for i := range all64 {
		all64[i] = uint16(i % 64)
	}
	b.Run("256_symbols_64", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = Spell(all64)
		}
	})
}

func BenchmarkParse(b *testing.B) {
	s256 := strings.Repeat("<00><05><10><15>", 64)
	b.Run("256_glyphs", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := Parse(s256); err != nil {
				b.Fatal(err)
			}
		}
	})
}
