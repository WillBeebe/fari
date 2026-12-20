package notation

import "testing"

func TestAcousticAlphabet(t *testing.T) {
	seen := map[Sound]bool{}
	prev := 0.0
	for i := uint16(0); i <= MaxSymbol64; i++ {
		hz, err := Frequency(i)
		if err != nil || hz <= prev {
			t.Fatalf("pitch %d: %v, %v", i, hz, err)
		}
		prev = hz
		wave, err := SoundOf(i)
		if err != nil || seen[wave] || wave == (Sound{}) || wave[0] != 0 || wave[len(wave)-1] != 0 {
			t.Fatalf("invalid symbol %d: %v", i, err)
		}
		seen[wave] = true
		if got, err := wave.Symbol(); err != nil || got != i {
			t.Fatalf("round-trip %d: %d, %v", i, got, err)
		}
		wave[6] ^= 1
		if _, err := wave.Symbol(); err == nil {
			t.Fatalf("accepted an edited cell for %d", i)
		}
	}
	if _, err := (Sound{}).Symbol(); err == nil {
		t.Fatal("silence is not a Fari symbol")
	}
	if _, err := SoundOf(64); err == nil {
		t.Fatal("accepted symbol 64")
	}
	if _, err := Frequency(65535); err == nil {
		t.Fatal("accepted symbol 65535")
	}
}

func TestSixBitWords(t *testing.T) {
	all := make([]uint16, 64)
	for i := range all {
		all[i] = uint16(i)
	}
	spelled := Spell(all)
	decoded, err := Parse64(spelled, 64)
	if err != nil || Spell(decoded) != spelled {
		t.Fatalf("round trip: %s, %v", Spell(decoded), err)
	}
	if _, err := Parse64(spelled, 63); err == nil {
		t.Fatal("length limit")
	}
	if _, err := ParseBounded(spelled, 64); err == nil {
		t.Fatal("widened old alphabet")
	}
	for _, word := range []string{"<64>", "<70>", "<59> ", "<1>", "<99>", "<:0>"} {
		if _, err := Parse64(word, 64); err == nil {
			t.Errorf("accepted %q", word)
		}
	}
}

func BenchmarkSoundSymbol(b *testing.B) {
	waves := make([]Sound, 64)
	for i := range waves {
		waves[i], _ = SoundOf(uint16(i))
	}
	b.ReportAllocs()
	var sink uint16
	for i := 0; i < b.N; i++ {
		sym, err := waves[i&63].Symbol()
		if err != nil {
			b.Fatal(err)
		}
		sink += sym
	}
	_ = sink
}
