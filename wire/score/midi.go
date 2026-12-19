package score

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/WillBeebe/fari/wire/notation"
)

// One monophonic track spells the exact source. Additional named tracks may
// carry the executed voices. Absolute note positions are in quarter-note ticks.
const sourceTrack = "Fari source/1"
const maxMidiBytes = 32 << 20
const maxMidiSource = 1 << 20

type MIDITurn struct {
	Speaker string
	Tokens  []uint16
}

func vlq(b []byte, n int) []byte {
	var a [4]byte
	i := 3
	a[i] = byte(n & 127)
	for n >>= 7; n != 0; n >>= 7 {
		i--
		a[i] = byte(n&127) | 128
	}
	return append(b, a[i:]...)
}
func midiName(name string) []byte {
	b := vlq([]byte{0, 255, 3}, len(name))
	return append(b, name...)
}
func midiNote(b []byte, rest int, pitch byte) []byte {
	b = vlq(b, rest)
	return append(b, 0x90, pitch, 80, 1, 0x80, pitch, 0)
}
func midiChunk(b, track []byte) []byte {
	b = append(b, "MTrk"...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(track)+4))
	b = append(b, track...)
	return append(b, 0, 255, 47, 0)
}

// WriteMIDI encodes literal glyphs as single notes and other source bytes
// as pairs of nibble notes. Source and voice tracks can be soloed in a DAW.
func WriteMIDI(src []byte, turns []MIDITurn) ([]byte, error) {
	if len(src) > maxMidiSource {
		return nil, errors.New("MIDI source exceeds 1 MiB")
	}
	track := midiName(sourceTrack)
	for s := string(src); len(s) > 0; {
		if g, ok := notation.Glyph(s); ok {
			track = midiNote(track, 0, 32+byte(g))
			s = s[4:]
			continue
		}
		hi, lo := notation.ByteSymbols(s[0])
		track = midiNote(track, 0, 96+byte(hi))
		track = midiNote(track, 0, 112+byte(lo))
		s = s[1:]
	}
	out := midiChunk([]byte("MThd\x00\x00\x00\x06\x00\x01\x00\x00\x00\x18"), track)
	type voice struct {
		track []byte
		end   int
	}
	var voices []*voice
	byName := map[string]*voice{}
	tick := 0
	for _, t := range turns {
		if tick+max(1, len(t.Tokens)) > 1<<20 || len(t.Speaker) > 128 {
			return nil, errors.New("MIDI voice score exceeds limit")
		}
		v := byName[t.Speaker]
		if v == nil {
			if len(voices) >= 1024 {
				return nil, errors.New("too many MIDI voices")
			}
			v = &voice{track: midiName("Voice: " + t.Speaker)}
			voices = append(voices, v)
			byName[t.Speaker] = v
		}
		for _, token := range t.Tokens {
			if token > 63 {
				return nil, fmt.Errorf("voice glyph %d exceeds MIDI glyph alphabet", token)
			}
			v.track = midiNote(v.track, tick-v.end, 32+byte(token))
			tick++
			v.end = tick
		}
		if len(t.Tokens) == 0 {
			tick++
		}
	}
	binary.BigEndian.PutUint16(out[10:], uint16(1+len(voices)))
	for _, v := range voices {
		out = midiChunk(out, v.track)
	}
	return out, nil
}

func readVLQ(r *bytes.Reader) (int, error) {
	n := 0
	for range 4 {
		v, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		n = (n << 7) + int(v&127)
		if v < 128 {
			return n, nil
		}
	}
	return 0, errors.New("invalid MIDI variable length")
}

func readTrack(data []byte) (string, []byte, error) {
	r := bytes.NewReader(data)
	var name string
	var notes []byte
	var status byte
	active := -1
	monophonic := true
	for r.Len() > 0 {
		if _, err := readVLQ(r); err != nil {
			return "", nil, err
		}
		b, err := r.ReadByte()
		if err != nil {
			return "", nil, err
		}
		if b >= 128 {
			status = b
		} else if status < 128 || status >= 240 {
			return "", nil, errors.New("invalid MIDI running status")
		} else {
			r.UnreadByte()
		}
		switch status {
		case 0xff, 0xf0, 0xf7:
			meta := byte(0)
			if status == 0xff {
				meta, err = r.ReadByte()
				if err != nil {
					return "", nil, err
				}
			}
			size, err := readVLQ(r)
			if err != nil || size > r.Len() {
				return "", nil, io.ErrUnexpectedEOF
			}
			payload := data[len(data)-r.Len():][:size]
			r.Seek(int64(size), io.SeekCurrent)
			if status == 0xff {
				if meta == 3 {
					if name != "" {
						return "", nil, errors.New("ambiguous MIDI track name")
					}
					name = string(payload)
				}
				if meta == 47 {
					if size != 0 || r.Len() != 0 {
						return "", nil, errors.New("invalid MIDI end of track")
					}
					if name == sourceTrack && (!monophonic || active >= 0) {
						return "", nil, errors.New("Fari MIDI source must be monophonic")
					}
					return name, notes, nil
				}
			}
			status = 0
		default:
			if status >= 240 {
				return "", nil, errors.New("unsupported MIDI status")
			}
			a, err := r.ReadByte()
			if err != nil || a >= 128 {
				return "", nil, errors.New("invalid MIDI channel event")
			}
			kind := status >> 4
			if kind == 12 || kind == 13 {
				continue
			}
			v, err := r.ReadByte()
			if err != nil || v >= 128 {
				return "", nil, errors.New("invalid MIDI channel event")
			}
			key := int(status&15)*128 + int(a)
			if kind == 9 && v != 0 {
				if active >= 0 {
					monophonic = false
				}
				active = key
				notes = append(notes, a)
			} else if kind == 8 || kind == 9 {
				if active != key {
					monophonic = false
				}
				active = -1
			}
		}
	}
	return "", nil, errors.New("missing MIDI end of track")
}

// ReadMIDI recovers the named source track, including after tempo, timing or
// velocity edits. Ambiguous source tracks and incomplete byte pairs fail.
func ReadMIDI(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxMidiBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxMidiBytes || len(data) < 14 || string(data[:4]) != "MThd" || binary.BigEndian.Uint32(data[4:]) != 6 || binary.BigEndian.Uint16(data[8:]) > 1 {
		return nil, errors.New("expected a bounded type 0 or 1 MIDI file")
	}
	tracks := int(binary.BigEndian.Uint16(data[10:]))
	data = data[14:]
	var src []byte
	found := false
	for range tracks {
		if len(data) < 8 || string(data[:4]) != "MTrk" {
			return nil, errors.New("missing MIDI track")
		}
		n := binary.BigEndian.Uint32(data[4:])
		data = data[8:]
		if uint64(n) > uint64(len(data)) {
			return nil, io.ErrUnexpectedEOF
		}
		name, notes, err := readTrack(data[:n])
		if err != nil {
			return nil, err
		}
		data = data[n:]
		if name != sourceTrack {
			continue
		}
		if found {
			return nil, errors.New("multiple Fari source tracks")
		}
		found = true
		for i := 0; i < len(notes); i++ {
			pitch := notes[i]
			switch {
			case pitch >= 32 && pitch <= 95:
				g := pitch - 32
				src = append(src, '<', '0'+g/10, '0'+g%10, '>')
			case pitch >= 96 && pitch <= 111 && i+1 < len(notes) && notes[i+1] >= 112:
				i++
				src = append(src, (pitch-96)<<4|(notes[i]-112))
			default:
				return nil, fmt.Errorf("invalid source note %d at note %d", pitch, i+1)
			}
			if len(src) > maxMidiSource {
				return nil, errors.New("MIDI source exceeds 1 MiB")
			}
		}
	}
	if len(data) != 0 || !found {
		return nil, errors.New("expected one Fari source track and no trailing data")
	}
	return src, nil
}
