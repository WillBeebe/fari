package stylesheet

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/stylesheet/internal/stylew5"
)

func TestStyleW5HexEscapeParityAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want rune
		ok   bool
	}{
		{"0041", 'A', true},
		{"0001F680", '🚀', true},
		{"0010ffff", 0x10ffff, true},
		{"001f", 0, false},
		{"007f", 0, false},
		{"d800", 0, false},
		{"dfff", 0, false},
		{"00110000", 0, false},
		{"zzzz", 0, false},
		{"000000000041", 'A', true}, // >8-char fallback parity with 5f8549f uint32 shift
		{"bad\xff", 0, false},
	} {
		got, ok := parseHexEscape(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("parseHexEscape(%q) = (%U, %v), want (%U, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if _, err := stylew5.TryParseHexEscape("12345678"); err != nil {
		t.Fatalf("TryParseHexEscape at cap failed: %v", err)
	}
	if _, err := stylew5.TryParseHexEscape("123456789"); err == nil {
		t.Fatal("TryParseHexEscape at cap+1 must fail explicitly")
	}
	if _, err := stylew5.TryParseHexEscape("ab\xff"); err == nil {
		t.Fatal("TryParseHexEscape on invalid UTF-8 must fail explicitly")
	}
}

func TestStyleW5HexColorParityAndBoundaries(t *testing.T) {
	approx := func(a, b float64) bool { return math.Abs(a-b) < 1e-12 }
	for _, tc := range []struct {
		in         string
		r, g, b, a float64
		ok         bool
	}{
		{"0f8", 0, 1, 8.0 / 15.0, 1, true},
		{"0f8c", 0, 1, 8.0 / 15.0, 12.0 / 15.0, true},
		{"171925", 0x17 / 255.0, 0x19 / 255.0, 0x25 / 255.0, 1, true},
		{"11223380", 0x11 / 255.0, 0x22 / 255.0, 0x33 / 255.0, 0x80 / 255.0, true},
		{"", 0, 0, 0, 0, false},
		{"12345", 0, 0, 0, 0, false},
		{"123456789", 0, 0, 0, 0, false},
		{"12g", 0, 0, 0, 0, false},
		{"11\xff", 0, 0, 0, 0, false},
	} {
		got, ok := parseHexColor(tc.in)
		if ok != tc.ok {
			t.Fatalf("parseHexColor(%q) ok = %v, want %v", tc.in, ok, tc.ok)
		}
		if ok && (!approx(got.r, tc.r) || !approx(got.g, tc.g) || !approx(got.b, tc.b) || !approx(got.a, tc.a)) {
			t.Fatalf("parseHexColor(%q) = %+v, want (%v,%v,%v,%v)", tc.in, got, tc.r, tc.g, tc.b, tc.a)
		}
	}
	if _, err := stylew5.TryParseHexColor("11223344"); err != nil {
		t.Fatalf("TryParseHexColor at cap failed: %v", err)
	}
	if _, err := stylew5.TryParseHexColor("112233445"); err == nil {
		t.Fatal("TryParseHexColor at cap+1 must fail explicitly")
	}
}

func TestStyleW5CSSWideKeywordsAndBoundaries(t *testing.T) {
	for _, kw := range []string{"none", "NONE", "Initial", "inherit", "unset", "revert", "Revert-Layer"} {
		if !isCSSWideKeyword(kw) {
			t.Fatalf("isCSSWideKeyword(%q) = false, want true", kw)
		}
		if validKeyframeName(kw) {
			t.Fatalf("validKeyframeName(%q) = true, want false", kw)
		}
	}
	for _, bad := range []string{"fade", strings.Repeat("a", 64), "bad\xffkw"} {
		if isCSSWideKeyword(bad) {
			t.Fatalf("isCSSWideKeyword(%q) = true, want false", bad)
		}
	}
	if _, err := stylew5.TryIsCssWideKeyword(strings.Repeat("a", 32)); err != nil {
		t.Fatalf("TryIsCssWideKeyword at cap failed: %v", err)
	}
	if _, err := stylew5.TryIsCssWideKeyword(strings.Repeat("a", 33)); err == nil {
		t.Fatal("TryIsCssWideKeyword at cap+1 must fail explicitly")
	}
}
