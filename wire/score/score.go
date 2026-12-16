// Package score turns verified Fari speech into a duet for two handsets.
package score

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

// Phrase holds one received frame. End must carry the entire assembled stream.
type Phrase struct {
	From   string
	Kind   string
	Tokens []uint16
}

const (
	rate      = 32000
	pulse     = rate * 3 / 10 // 300 ms
	channels  = 2
	stride    = channels * 2 // 16-bit PCM
	ring      = 4            // including the attack pulse
	maxPulses = 8192
)

// Render writes a stereo PCM WAV. Zero rests and 01–15 ascend from D3 to D5
// in D Dorian. The left handset plucks, the right sings. These are local
// listening conventions. They assign no meanings to symbols on the wire.
//
// Each utterance gets a breath before the next. An empty question has its
// own silent beat. Provisional and cancelled speech never enters the mix.
func Render(w io.Writer, phrases []Phrase) error {
	var t Tape
	for _, p := range phrases {
		if err := t.Append(p); err != nil {
			return err
		}
	}
	return t.Render(w)
}

// Tape stores completed speech with two symbols per byte, even across phrase
// boundaries. The zero value is ready for use. Do not copy an active Tape.
type Tape struct {
	payload               []byte
	phrases               []span
	symbols, pulses, seen int
}

type span struct {
	count uint16
	voice uint8
}

// PayloadBytes excludes phrase metadata, slice capacity and playback scratch.
func (t *Tape) PayloadBytes() int { return len(t.payload) }

// Reset releases the packed score and metadata for collection.
func (t *Tape) Reset() { *t = Tape{} }

// Append copies one completed phrase. A rejected phrase leaves the tape intact.
func (t *Tape) Append(p Phrase) error {
	if p.Kind == "part" || p.Kind == "cancel" {
		t.seen++
		return nil
	}
	var voice uint8
	if p.From == "b" {
		voice = 1
	} else if p.From != "a" {
		return fmt.Errorf("phrase %d: unknown handset %q", t.seen+1, p.From)
	}
	n := max(1, len(p.Tokens))
	if n > maxPulses-t.pulses-(ring-1) {
		return fmt.Errorf("score exceeds %d pulses", maxPulses)
	}
	for _, symbol := range p.Tokens {
		if symbol > 15 {
			return fmt.Errorf("phrase %d: symbol %d outside 00–15", t.seen+1, symbol)
		}
	}

	size := (t.symbols + len(p.Tokens) + 1) / 2
	t.payload = append(t.payload, make([]byte, size-len(t.payload))...)
	for _, symbol := range p.Tokens {
		t.payload[t.symbols/2] |= byte(symbol) << (4 * (t.symbols % 2))
		t.symbols++
	}
	t.phrases = append(t.phrases, span{uint16(len(p.Tokens)), voice})
	t.pulses += n + 1 // at least one pulse plus a breath
	t.seen++
	return nil
}

// Render streams one pulse at a time. Playback never consumes the tape.
func (t *Tape) Render(w io.Writer) error {
	if t.pulses == 0 {
		return header(w, 0)
	}
	// The final note and its breath already count toward the release.
	if err := header(w, (t.pulses+ring-2)*pulse*stride); err != nil {
		return err
	}
	m := mixer{notes: make([][16][]float64, limits.V0.ScoreVoices), window: make([][channels]float64, ring*pulse), pcm: make([]byte, pulse*stride)}
	i := 0
	for _, p := range t.phrases {
		for range p.count {
			symbol := (t.payload[i/2] >> (4 * (i % 2))) & 15
			if err := m.beat(w, int(p.voice), uint16(symbol)); err != nil {
				return err
			}
			i++
		}
		if p.count == 0 {
			if err := m.beat(w, 0, 0); err != nil {
				return err
			}
		}
		if err := m.beat(w, 0, 0); err != nil {
			return err
		}
	}
	for range ring - 2 {
		if err := m.beat(w, 0, 0); err != nil {
			return err
		}
	}
	return nil
}

type mixer struct {
	notes  [][16][]float64
	window [][channels]float64
	pcm    []byte
}

const reflection = rate * 67 / 1000

func (m *mixer) beat(w io.Writer, voice int, symbol uint16) error {
	if symbol != 0 {
		if m.notes == nil {
			m.notes = make([][16][]float64, limits.V0.ScoreVoices)
		}
		note := &m.notes[voice][symbol]
		if *note == nil {
			*note = tone(voice, symbol)
		}
		for i, x := range *note {
			m.window[i][voice] += x
			m.window[i][1-voice] += 0.62 * x
			m.window[i+reflection][1-voice] += 0.13 * x
		}
	}

	for i, sample := range m.window[:pulse] {
		for ch, x := range sample {
			v := int16(math.Round(32767 * max(-1, min(1, x))))
			binary.LittleEndian.PutUint16(m.pcm[i*stride+ch*2:], uint16(v))
		}
	}
	copy(m.window, m.window[pulse:])
	clear(m.window[len(m.window)-pulse:])
	return write(w, m.pcm)
}

func tone(voice int, symbol uint16) []float64 {
	steps := [...]int{0, 2, 3, 5, 7, 9, 10}
	i := int(symbol) - 1
	midi := 50 + 12*(i/7) + steps[i%7]
	hz := 440 * math.Exp2(float64(midi-69)/12)
	buf := make([]float64, ring*pulse-reflection)
	for j := range buf {
		t := float64(j) / rate
		p := 2 * math.Pi * hz * t
		fade := min(1, float64(len(buf)-1-j)/(rate*0.08))
		if voice == 0 {
			// Soft mallet with upper partials that decay first.
			env := (1 - math.Exp(-230*t)) * math.Exp(-4.3*t)
			upper := 0.32*math.Sin(2*p) + 0.15*math.Sin(3.01*p) + 0.08*math.Sin(4.13*p)
			buf[j] = 0.47 * fade * env * (math.Sin(p) + math.Exp(-6*t)*upper)
		} else {
			// Rounder reed with a slower attack and a hint of vibrato.
			env := (1 - math.Exp(-38*t)) * math.Exp(-1.65*t-5*max(0, t-0.22))
			p += 0.11 * math.Sin(2*math.Pi*5*t) * min(1, t/0.3)
			buf[j] = 0.43 * fade * env * (math.Sin(p) + 0.13*math.Sin(2*p) + 0.21*math.Sin(3*p))
		}
	}
	return buf
}

func header(w io.Writer, size int) error {
	var h [44]byte
	copy(h[:], "RIFF")
	copy(h[8:], "WAVEfmt ")
	copy(h[36:], "data")
	le := binary.LittleEndian
	le.PutUint32(h[4:], uint32(size+36))
	le.PutUint32(h[16:], 16)
	le.PutUint16(h[20:], 1)
	le.PutUint16(h[22:], channels)
	le.PutUint32(h[24:], rate)
	le.PutUint32(h[28:], rate*stride)
	le.PutUint16(h[32:], stride)
	le.PutUint16(h[34:], 16)
	le.PutUint32(h[40:], uint32(size))
	return write(w, h[:])
}

func write(w io.Writer, buf []byte) error {
	n, err := w.Write(buf)
	if err == nil && n != len(buf) {
		return io.ErrShortWrite
	}
	return err
}
