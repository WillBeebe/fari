package score

import (
	"bytes"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
)

func TestTapeAlphabetBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		tape *Tape
		max  uint16
	}{
		{"zero", &Tape{}, 15},
		{"v0", NewTape(limits.V0), 15},
		{"v1", NewTape(limits.V1), 15},
		{"Fari 3", NewTape64(), 63},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tape := tc.tape
			if err := tape.Append(Phrase{"b", "say", []uint16{tc.max}}); err != nil {
				t.Fatal(err)
			}
			for _, invalid := range []uint16{tc.max + 1, 65535} {
				word := []uint16{tc.max, invalid}
				if err := tape.Append(Phrase{"a", "say", word}); err == nil {
					t.Fatalf("phrase accepted %d", invalid)
				}
				if err := tape.AppendChord(Chord{Voices: []Voice{{Tokens: word, Count: 1}}}); err == nil {
					t.Fatalf("chord accepted %d", invalid)
				}
			}
			if tape.PayloadBytes() != 1 || tape.seen != 1 || tape.pulses != 2 {
				t.Fatal("rejection changed the score")
			}
		})
	}
}

func TestTape64Storage(t *testing.T) {
	tape := NewTape64()
	word := []uint16{16, 31, 63}
	if err := tape.Append(Phrase{"a", "say", word}); err != nil {
		t.Fatal(err)
	}
	if err := tape.Append(Phrase{"b", "say", []uint16{0, 32}}); err != nil {
		t.Fatal(err)
	}
	chord := Chord{Voices: []Voice{
		{Tokens: word, Count: 1}, {Tokens: []uint16{15, 31, 63}, Count: 1}, {Tokens: word, Count: 1},
	}}
	if err := tape.AppendChord(chord); err != nil {
		t.Fatal(err)
	}
	clear(word)
	if tape.PayloadBytes() != 11 || !bytes.Equal(tape.payload, []byte{16, 31, 63, 0, 32}) {
		t.Fatalf("unexpected packed payload %x (%d bytes)", tape.payload, tape.PayloadBytes())
	}
	voices := tape.chords[0].voices
	if len(voices) != 2 || !bytes.Equal(voices[0].packed, []byte{16, 31, 63}) || !bytes.Equal(voices[1].packed, []byte{15, 31, 63}) {
		t.Fatal("wide chord lost a voice, symbol or ranking")
	}
	tape.Reset()
	if tape.PayloadBytes() != 0 {
		t.Fatal("reset retained score")
	}
	large := make([]uint16, limits.V1.StreamSymbols)
	large[len(large)-1] = 63
	if err := tape.Append(Phrase{"b", "end", large}); err != nil || tape.PayloadBytes() != len(large) {
		t.Fatalf("reset changed alphabet or bounds: %v, %d bytes", err, tape.PayloadBytes())
	}
}

func TestTape64ChoirAndLegacyPCM(t *testing.T) {
	mix := func(tape *Tape, high uint16) []byte {
		t.Helper()
		if err := tape.Append(Phrase{"a", "say", []uint16{0, 12, 15}}); err != nil {
			t.Fatal(err)
		}
		if err := tape.AppendChord(Chord{Voices: []Voice{
			{Tokens: []uint16{0, 0, high}, Count: 2},
			{Tokens: []uint16{7, 8}, Count: 1},
		}}); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := tape.Render(&buf); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	legacy := mix(NewTape(limits.V1), 15)
	if !bytes.Equal(mix(NewTape64(), 15), legacy) {
		t.Fatal("low symbols changed waveform in Fari 3")
	}
	high := mix(NewTape64(), 63)
	const beforeHigh = riffHeaderBytes + 6*pulse*stride
	if !bytes.Equal(high[:beforeHigh], legacy[:beforeHigh]) || bytes.Equal(high[beforeHigh:], legacy[beforeHigh:]) {
		t.Fatal("expected only the final chord note to differ between 15 and 63")
	}
}
