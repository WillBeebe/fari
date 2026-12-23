package million8cat_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/million8cat"
)

var goldenEdge = million8cat.Word{0, 1, 63, 64, 65535, 65536, 999998, 999999}

func TestConstantsAndByteCodecPin(t *testing.T) {
	if million8cat.Profile != "fari/million8/v1" {
		t.Fatalf("Profile = %q", million8cat.Profile)
	}
	if million8cat.CatalogID != "catena8_v1" {
		t.Fatalf("CatalogID = %q", million8cat.CatalogID)
	}
	if million8cat.Count != 1_000_000 || million8cat.MaxID != 999_999 {
		t.Fatalf("Count/MaxID = %d/%d", million8cat.Count, million8cat.MaxID)
	}
	if million8cat.Lanes != 8 || million8cat.WordBytes != 20 || million8cat.LiteralBytes != 64 {
		t.Fatalf("geometry = %d/%d/%d", million8cat.Lanes, million8cat.WordBytes, million8cat.LiteralBytes)
	}
	if million8cat.MaxWindowWords != 144 || million8cat.MaxWindowIDs != 1152 || million8cat.MaxTextWindowTokens != 1151 {
		t.Fatalf("window limits = %d/%d/%d", million8cat.MaxWindowWords, million8cat.MaxWindowIDs, million8cat.MaxTextWindowTokens)
	}
	if million8cat.ByteCodecName != "cogitamus-byte-codec/v1" {
		t.Fatalf("ByteCodecName = %q", million8cat.ByteCodecName)
	}
	const wantBytePin = "9cedcd456e6f5a64f041d2fd2b0cb8789a06f5ee222969ca37fe7a1bacefb612"
	if got := million8cat.ByteCodecPin(); got != wantBytePin {
		t.Fatalf("ByteCodecPin() = %s, want %s", got, wantBytePin)
	}
}

func TestGoldenVectors(t *testing.T) {
	vectors := []struct {
		word     million8cat.Word
		hex      string
		spelling string
	}{
		{
			word:     million8cat.Word{},
			hex:      strings.Repeat("00", 20),
			spelling: strings.Repeat("<000000>", 8),
		},
		{
			word:     million8cat.Word{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999},
			hex:      strings.Repeat("f423f", 8),
			spelling: strings.Repeat("<999999>", 8),
		},
		{
			word:     goldenEdge,
			hex:      "00000000010003f000400ffff10000f423ef423f",
			spelling: "<000000><000001><000063><000064><065535><065536><999998><999999>",
		},
		{
			word:     million8cat.Word{939231, 109334, 532187, 926666, 675122, 100000, 826679, 667901},
			hex:      "e54df1ab1681edbe23caa4d32186a0c9d37a30fd",
			spelling: "<939231><109334><532187><926666><675122><100000><826679><667901>",
		},
	}

	for _, tc := range vectors {
		if err := tc.word.Validate(); err != nil {
			t.Fatalf("Validate(%v): %v", tc.word, err)
		}
		b, err := tc.word.Pack()
		if err != nil || hex.EncodeToString(b[:]) != tc.hex {
			t.Fatalf("Pack(%v) = %x, %v; want %s", tc.word, b, err, tc.hex)
		}
		b2, err := million8cat.Pack(tc.word)
		if err != nil || b2 != b {
			t.Fatalf("func Pack(%v) = %x, %v", tc.word, b2, err)
		}
		got, err := million8cat.Unpack(b[:])
		if err != nil || got != tc.word {
			t.Fatalf("Unpack(%s) = %v, %v; want %v", tc.hex, got, err, tc.word)
		}
		s, err := tc.word.Spell()
		if err != nil || s != tc.spelling {
			t.Fatalf("Spell(%v) = %q, %v; want %q", tc.word, s, err, tc.spelling)
		}
		s2, err := million8cat.Spell(tc.word)
		if err != nil || s2 != s {
			t.Fatalf("func Spell(%v) = %q, %v", tc.word, s2, err)
		}
		parsed, err := million8cat.Parse(s)
		if err != nil || parsed != tc.word {
			t.Fatalf("Parse(%q) = %v, %v; want %v", s, parsed, err, tc.word)
		}
	}
}

func TestAllOneMillionIDsAcrossAllLanes(t *testing.T) {
	for n := 0; n < million8cat.Count; n++ {
		if !million8cat.ID(n).Valid() {
			t.Fatalf("ID(%d).Valid() = false", n)
		}
		var w million8cat.Word
		for lane := range w {
			w[lane] = million8cat.ID((n + lane*8191) % million8cat.Count)
		}
		packed, err := w.Pack()
		if err != nil {
			t.Fatalf("Pack n=%d: %v", n, err)
		}
		unpacked, err := million8cat.Unpack(packed[:])
		if err != nil || unpacked != w {
			t.Fatalf("Unpack n=%d: got %v, %v; want %v", n, unpacked, err, w)
		}
		spelled, err := w.Spell()
		if err != nil {
			t.Fatalf("Spell n=%d: %v", n, err)
		}
		parsed, err := million8cat.Parse(spelled)
		if err != nil || parsed != w {
			t.Fatalf("Parse n=%d: got %v, %v; want %v", n, parsed, err, w)
		}
	}
}

func TestReservedIDsAndMalformedInputsRejected(t *testing.T) {
	reserved := []million8cat.ID{1_000_000, 1_000_001, 1_048_575, 1_048_576, ^million8cat.ID(0)}
	for _, bad := range reserved {
		if bad.Valid() {
			t.Fatalf("ID(%d).Valid() = true, want false", bad)
		}
	}

	for lane := range million8cat.Lanes {
		for _, bad := range reserved {
			w := goldenEdge
			w[lane] = bad
			if err := w.Validate(); err == nil {
				t.Fatalf("Validate accepted reserved %d at lane %d", bad, lane)
			}
			if b, err := w.Pack(); err == nil || b != [million8cat.WordBytes]byte{} {
				t.Fatalf("Pack accepted reserved %d at lane %d", bad, lane)
			}
			if s, err := w.Spell(); err == nil || s != "" {
				t.Fatalf("Spell accepted reserved %d at lane %d", bad, lane)
			}
			if bad > 1_048_575 {
				continue
			}
			// Manually bit-pack the 20-bit reserved ID into raw wire bytes.
			var raw [million8cat.WordBytes]byte
			for k := range 20 {
				bitIdx := lane*20 + k
				raw[bitIdx/8] |= byte((bad>>(19-k))&1) << (7 - bitIdx%8)
			}
			if got, err := million8cat.Unpack(raw[:]); err == nil || got != (million8cat.Word{}) {
				t.Fatalf("Unpack accepted reserved %d at lane %d: %v", bad, lane, got)
			}
		}
	}

	for _, n := range []int{0, 1, 19, 21, 39, 40} {
		if _, err := million8cat.Unpack(make([]byte, n)); err == nil {
			t.Errorf("Unpack accepted %d bytes", n)
		}
	}

	const validLit = "<000000><000001><000063><000064><065535><065536><999998><999999>"
	badLiterals := []string{
		"",
		validLit[:63],
		validLit + " ",
		" " + validLit,
		validLit[8:],
		validLit + "<000000>",
		"<00000+>" + validLit[8:],
		"<-00001>" + validLit[8:],
		"<00000a>" + validLit[8:],
		"[000000]" + validLit[8:],
		"<000000}" + validLit[8:],
		"<００００００>" + validLit[8:],
	}
	for _, bad := range badLiterals {
		if _, err := million8cat.Parse(bad); err == nil {
			t.Errorf("Parse accepted invalid literal %q", bad)
		}
	}
}

func TestPackWordsAndUnpackWords(t *testing.T) {
	// Empty slice round-trips cleanly.
	packed, err := million8cat.PackWords(nil)
	if err != nil || len(packed) != 0 {
		t.Fatalf("PackWords(nil) = %d, %v", len(packed), err)
	}
	unpacked, err := million8cat.UnpackWords(packed)
	if err != nil || len(unpacked) != 0 {
		t.Fatalf("UnpackWords(empty) = %d, %v", len(unpacked), err)
	}

	// 144-word full tile window round-trip.
	words := make([]million8cat.Word, million8cat.MaxWindowWords)
	for i := range words {
		for lane := range million8cat.Lanes {
			words[i][lane] = million8cat.ID((i*997 + lane*131071) % million8cat.Count)
		}
	}
	packed, err = million8cat.PackWords(words)
	if err != nil || len(packed) != million8cat.MaxWindowWords*million8cat.WordBytes {
		t.Fatalf("PackWords(144) = %d, %v", len(packed), err)
	}
	unpacked, err = million8cat.UnpackWords(packed)
	if err != nil || len(unpacked) != len(words) {
		t.Fatalf("UnpackWords(144) = %d, %v", len(unpacked), err)
	}
	for i := range words {
		if unpacked[i] != words[i] {
			t.Fatalf("word %d mismatch: got %v want %v", i, unpacked[i], words[i])
		}
	}

	// Non-multiple-of-20 byte slices rejected.
	for _, badLen := range []int{1, 19, 21, 39, 41, 2879, 2881} {
		if _, err := million8cat.UnpackWords(make([]byte, badLen)); err == nil {
			t.Errorf("UnpackWords accepted length %d", badLen)
		}
	}

	// Reserved ID in last word rejected by PackWords and UnpackWords.
	badWords := append([]million8cat.Word(nil), words...)
	badWords[len(badWords)-1][7] = million8cat.Count
	if _, err := million8cat.PackWords(badWords); err == nil {
		t.Fatal("PackWords accepted reserved ID")
	}

	corruptBytes := bytes.Clone(packed)
	// Set last word lane 7 to 0xfffff (1048575, reserved).
	lastOff := (len(words) - 1) * million8cat.WordBytes
	corruptBytes[lastOff+17] |= 0x0f
	corruptBytes[lastOff+18] = 0xff
	corruptBytes[lastOff+19] = 0xff
	if _, err := million8cat.UnpackWords(corruptBytes); err == nil {
		t.Fatal("UnpackWords accepted reserved ID in last word")
	}
}

func TestBundleDigest(t *testing.T) {
	zeroDigest := strings.Repeat("00", 32)
	const wantZeroPin = "0a87674679ac8855d83a06f80d6af205759dbbf00305edc04a8c049aa26bb984"
	got, err := million8cat.BundleDigest(zeroDigest)
	if err != nil || got != wantZeroPin {
		t.Fatalf("BundleDigest(zero) = %s, %v; want %s", got, err, wantZeroPin)
	}

	for _, bad := range []string{
		"",
		zeroDigest[1:],
		zeroDigest + "0",
		"A" + zeroDigest[1:],
		"g" + zeroDigest[1:],
		strings.ToUpper(wantZeroPin),
	} {
		if _, err := million8cat.BundleDigest(bad); err == nil {
			t.Errorf("BundleDigest accepted invalid digest %q", bad)
		}
	}

	sample := []byte("{\"schema\":\"test\"}\n")
	rawSum := sha256.Sum256(sample)
	viaHex, err := million8cat.BundleDigest(hex.EncodeToString(rawSum[:]))
	if err != nil {
		t.Fatal(err)
	}
	if direct := million8cat.BundleDigestOf(sample); direct != viaHex {
		t.Fatalf("BundleDigestOf = %s, want %s", direct, viaHex)
	}
}
