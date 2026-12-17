package score

import (
	"bytes"
	"crypto/sha256"
	"io"
	"slices"
	"testing"
)

// Test every payload value against the actual stereo samples. Use small
// batches to keep the exhaustive test independent of WAV size and RAM.
func TestAllWireTokenSounds(t *testing.T) {
	var batch [256]uint16
	seen := make(map[[32]byte]uint16, 1<<16)
	for high := range 256 {
		for low := range batch {
			batch[low] = uint16(high<<8 | low)
		}
		var wav bytes.Buffer
		if err := WriteTokens(&wav, batch[:]); err != nil {
			t.Fatal(err)
		}
		notes := wav.Bytes()[riffHeaderBytes:]
		if len(notes) != 2*cellBytes*len(batch) {
			t.Fatal("unexpected duration")
		}
		for _, token := range batch {
			digest := sha256.Sum256(notes[:2*cellBytes])
			if prev, duplicate := seen[digest]; duplicate {
				t.Fatalf("%04x sounds like %04x", token, prev)
			}
			seen[digest] = token
			notes = notes[2*cellBytes:]
		}
		got, err := ReadTokens(&wav)
		if err != nil || !slices.Equal(got, batch[:]) {
			t.Fatalf("batch %d: %v", high, err)
		}
	}
	if len(seen) != 65536 {
		t.Fatal(len(seen))
	}
	if err := WriteTokens(io.Discard, make([]uint16, 65537)); err == nil {
		t.Fatal("oversized payload")
	}
	var wav bytes.Buffer
	if err := WriteTokens(&wav, []uint16{0x0000, 0x0001, 0x0010, 0xfd00, 0xffff}); err != nil {
		t.Fatal(err)
	}
	wav.Bytes()[riffHeaderBytes+1] ^= 1
	if _, err := ReadTokens(&wav); err == nil {
		t.Fatal("corrupt payload")
	}
}
