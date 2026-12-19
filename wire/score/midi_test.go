package score

import (
	"bytes"
	"testing"
)

func TestMIDINoteEdit(t *testing.T) {
	src := []byte("# hearing 🎵\r\n<00><63><63>\n")
	file, err := WriteMIDI(src, []MIDITurn{{"a", []uint16{63}}, {"b", []uint16{0}}})
	if err != nil {
		t.Fatal(err)
	}
	phrase := midiNote(nil, 0, 95)
	i := bytes.Index(file, phrase)
	if i < 0 {
		t.Fatal("missing literal glyph")
	}
	file[i+2] = 94
	file[i+6] = 94
	got, err := ReadMIDI(bytes.NewReader(file))
	if err != nil || !bytes.Equal(got, bytes.Replace(src, []byte("<63>"), []byte("<62>"), 1)) {
		t.Fatal(string(got), err)
	}
	file[i+6] = 95
	if _, err := ReadMIDI(bytes.NewReader(file)); err == nil {
		t.Fatal("accepted unmatched note-off")
	}
}
func TestMIDIRunningStatus(t *testing.T) {
	head := []byte("MThd\x00\x00\x00\x06\x00\x00\x00\x01\x00\x18")
	track := append(midiName(sourceTrack), 0, 0x90, 32, 64, 1, 32, 0, 0, 33, 64, 2, 33, 0)
	f := midiChunk(head, track)
	got, err := ReadMIDI(bytes.NewReader(f))
	if err != nil || string(got) != "<00><01>" {
		t.Fatal(string(got), err)
	}
	for _, bad := range [][]byte{f[:len(f)-1], append(bytes.Clone(f), 0), midiChunk(head, append(midiName(sourceTrack), midiNote(nil, 0, 96)...))} {
		if _, err := ReadMIDI(bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted malformed MIDI")
		}
	}
}
