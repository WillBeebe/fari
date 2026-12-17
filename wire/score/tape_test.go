package score

import (
	"bytes"
	"testing"
)

func TestTapeRetainsOnlyCompletedSpeech(t *testing.T) {
	var tape Tape
	original := []uint16{1, 0, 15}
	for _, p := range []Phrase{
		{"a", "part", []uint16{1}}, {"a", "end", original},
		{"b", "part", []uint16{7}}, {"b", "cancel", nil},
		{"b", "which", nil}, {"a", "clarify", []uint16{8}},
		{"b", "echo", []uint16{12, 4, 5}},
	} {
		if err := tape.Append(p); err != nil {
			t.Fatal(err)
		}
	}
	clear(original)
	if tape.PayloadBytes() != 4 || !bytes.Equal(tape.payload, []byte{0x01, 0x8f, 0x4c, 0x05}) {
		t.Fatalf("wrong nibble packing: %x", tape.payload)
	}
	// Compare with the original unpacked pulse sequence, including symbol 00,
	// empty questions, breaths and final release.
	beats := [][]int{
		{0, 1}, {0, 0}, {0, 15}, nil,
		nil, nil, {0, 8}, nil,
		{1, 12}, {1, 4}, {1, 5}, nil,
		nil, nil,
	}
	var want bytes.Buffer
	if err := header(&want, len(beats)*pulse*stride); err != nil {
		t.Fatal(err)
	}
	m := newMixer()
	for _, b := range beats {
		var err error
		if b == nil {
			err = m.flush(&want)
		} else {
			err = m.beat(&want, b[0], uint16(b[1]))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tape.Render(&brokenWriter{}); err == nil {
		t.Fatal("lost playback error")
	}
	for range 2 {
		var got bytes.Buffer
		if err := tape.Render(&got); err != nil || !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatalf("packed playback changed the WAV: %v", err)
		}
	}
	tape.Reset()
	if tape.PayloadBytes() != 0 || tape.payload != nil || tape.phrases != nil || tape.symbols+tape.pulses+tape.seen != 0 {
		t.Fatal("released tape retained state")
	}
}

func TestTapeAppendAtomic(t *testing.T) {
	var tape Tape
	if err := tape.Append(Phrase{"a", "say", []uint16{1}}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Phrase{
		{"c", "say", []uint16{1}},
		{"b", "say", []uint16{14, 16}},
		{"b", "say", make([]uint16, maxPulses)},
	} {
		if err := tape.Append(bad); err == nil {
			t.Fatal("invalid phrase accepted")
		}
	}
	if err := tape.Append(Phrase{"b", "echo", []uint16{2}}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tape.payload, []byte{0x21}) || tape.pulses != 4 || tape.seen != 2 || len(tape.phrases) != 2 {
		t.Fatal("rejected append changed the tape")
	}
}

func TestTapeStream(t *testing.T) {
	var tape Tape
	if err := tape.Append(Phrase{"a", "end", make([]uint16, 4096)}); err != nil {
		t.Fatal(err)
	}
	if tape.PayloadBytes() != 2048 {
		t.Fatalf("expected 2048 retained symbol bytes, got %d", tape.PayloadBytes())
	}
}

func BenchmarkTape4096(b *testing.B) {
	p := Phrase{"a", "end", make([]uint16, 4096)}
	b.ReportAllocs()
	for b.Loop() {
		var tape Tape
		if err := tape.Append(p); err != nil {
			b.Fatal(err)
		}
	}
}
