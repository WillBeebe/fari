package ac

import (
	"slices"
	"strings"
	"testing"
)

func makeStatesSet(targetStates int) []string {
	need := targetStates - 1
	base, rem := need/4, need%4
	heads := []byte{'a', 'b', 'c', 'd'}
	out := make([]string, 4)
	for i, h := range heads {
		n := base
		if i < rem {
			n++
		}
		out[i] = string(h) + strings.Repeat("x", n-1) + "z"
	}
	return out
}

func TestBuildEligibilityAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []string
	}{
		{"lt4", []string{"a", "b", "c"}},
		{"empty_member", []string{"a", "b", "c", ""}},
		{"control_byte", []string{"aa", "bb", "cc", "d\ne"}},
		{"del_byte", []string{"aa", "bb", "cc", "d\x7fe"}},
		{"non_ascii", []string{"aa", "bb", "cc", "café"}},
	} {
		if dfa := Build(tc.in); dfa != nil {
			t.Fatalf("Build(%s) = %+v, want nil", tc.name, dfa)
		}
	}

	d254 := Build(makeStatesSet(254))
	if d254 == nil || d254.NumStates != 254 || d254.UseUint16() || d254.Sentinel() != 0xFF {
		t.Fatalf("d254 = %+v, want 254 states / uint8 / 0xFF", d254)
	}
	d255 := Build(makeStatesSet(255))
	if d255 == nil || d255.NumStates != 255 || !d255.UseUint16() || d255.Sentinel() != 0xFFFF {
		t.Fatalf("d255 = %+v, want 255 states / uint16 / 0xFFFF", d255)
	}

	// 63 distinct chars -> width 64; 1024*64 = 65536 (ok), 1025*64 = 65600 (nil fallback).
	makeWidth64 := func(targetStates int) []string {
		out := makeStatesSet(targetStates)
		extras := "efghijklmnopqrstuvwyABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_"
		for i := 0; i < len(extras); i++ {
			out = append(out, string(extras[i]))
		}
		return out
	}
	dExact := Build(makeWidth64(1024))
	if dExact == nil || dExact.NumStates != 1024 || dExact.AlphaSize != 63 || dExact.Width() != 64 {
		t.Fatalf("dExact = %+v, want 1024 states / alphaSize 63", dExact)
	}
	if dOver := Build(makeWidth64(1025)); dOver != nil {
		t.Fatalf("dOver = %+v, want nil (>%d entries)", dOver, MaxTableEntries)
	}

	// Printable ASCII endpoints 32 (' ') and 126 ('~') map to indices 0 and 94.
	dBounds := Build([]string{" a", "b~", " ~", "~ "})
	if dBounds == nil || dBounds.Alpha[0] == 0 || dBounds.Alpha[94] == 0 || dBounds.MinLen != 2 {
		t.Fatalf("unexpected ASCII endpoint DFA: %+v", dBounds)
	}

	// Accept propagation via failure links drops unreachable descendant of "abcd" when "bc" exists.
	dProp := Build([]string{"abcd", "bc", "xy", "zw"})
	if dProp == nil || dProp.NumStates != 6 {
		t.Fatalf("dProp = %+v, want 6 states", dProp)
	}

	// Deterministic regardless of input order or redundant prefixed extensions.
	a := Build([]string{"zw", "xy", "bc", "abcd", "bcdef"})
	b := Build([]string{"abcd", "bc", "xy", "zw"})
	if a.Alpha != b.Alpha || a.NumStates != b.NumStates || !slices.Equal(a.Trans, b.Trans) {
		t.Fatalf("Build output depends on input ordering or redundant prefixes")
	}
}
