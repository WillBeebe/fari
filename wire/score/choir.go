package score

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"

	"github.com/WillBeebe/fari/wire/limits"
)

// Voice is one verified reply word in a choir chord together with the number of
// singers who sang it. Multiple entries carrying identical Tokens are summed
// before ranking. Empty Tokens or zero Count represent silence/abstentions and
// do not consume a voice slot.
type Voice struct {
	Tokens []uint16
	Count  int
}

// Chord holds the collected verified replies to one group send.
type Chord struct {
	Voices []Voice
}

type chordVoiceSpan struct {
	packed    []byte
	length    uint32
	leftGain  float64
	rightGain float64
}

type chordSpan struct {
	voices      []chordVoiceSpan
	steps       uint64 // max(1, max_v len(tokens_v)); always >= 1
	packedBytes int
}

const choirMaxLog2Singers = 14 // log2(limits.V1.Actors) = log2(16384) = 14

func prepareChord(seen uint64, c Chord, a tapeAlphabet) (chordSpan, error) {
	type entry struct {
		key   []byte // one symbol per byte
		count uint64
	}
	index := make(map[string]int, min(len(c.Voices), limits.V1.ScoreVoices))
	var entries []entry
	var scratch []byte

	for _, v := range c.Voices {
		if v.Count < 0 {
			return chordSpan{}, fmt.Errorf("chord %d: negative singer count %d", seen+1, v.Count)
		}
		if uint64(len(v.Tokens)) > math.MaxUint32 {
			return chordSpan{}, fmt.Errorf("chord %d: %d symbols exceeds 32-bit phrase length", seen+1, len(v.Tokens))
		}
		if cap(scratch) < len(v.Tokens) {
			scratch = make([]byte, len(v.Tokens))
		} else {
			scratch = scratch[:len(v.Tokens)]
		}
		for i, symbol := range v.Tokens {
			if symbol > a.maxSymbol() {
				return chordSpan{}, fmt.Errorf("chord %d: symbol %d outside 00–%d", seen+1, symbol, a.maxSymbol())
			}
			scratch[i] = byte(symbol)
		}
		if v.Count == 0 || len(v.Tokens) == 0 {
			continue
		}
		add := uint64(v.Count)
		if idx, ok := index[string(scratch)]; ok {
			if add > math.MaxUint64-entries[idx].count {
				return chordSpan{}, fmt.Errorf("chord %d: singer count overflows uint64", seen+1)
			}
			entries[idx].count += add
			continue
		}
		owned := bytes.Clone(scratch)
		index[string(owned)] = len(entries)
		entries = append(entries, entry{key: owned, count: add})
	}

	if len(entries) == 0 {
		return chordSpan{steps: 1}, nil
	}

	// Descending singer count, breaking ties by lexicographically smallest Tokens.
	slices.SortFunc(entries, func(a, b entry) int {
		if d := cmp.Compare(b.count, a.count); d != 0 {
			return d
		}
		return bytes.Compare(a.key, b.key)
	})
	if len(entries) > limits.V1.ScoreVoices {
		entries = entries[:limits.V1.ScoreVoices]
	}

	var totalKept uint64
	var sumW float64
	weights := make([]float64, len(entries))
	for i, e := range entries {
		if e.count > math.MaxUint64-totalKept {
			return chordSpan{}, fmt.Errorf("chord %d: kept singer count overflows uint64", seen+1)
		}
		totalKept += e.count
		w := math.Sqrt(float64(e.count))
		weights[i] = w
		sumW += w
	}
	master := 0.60 + 0.35*min(1, math.Log2(float64(totalKept))/choirMaxLog2Singers)

	voices := make([]chordVoiceSpan, len(entries))
	var steps uint64 = 1
	var packedBytes int
	for i, e := range entries {
		pan := 0.5
		if len(entries) > 1 {
			pan = float64(i) / float64(len(entries)-1)
		}
		gain := (weights[i] / sumW) * master
		left := gain * math.Cos(pan*math.Pi/2)
		right := gain * math.Sin(pan*math.Pi/2)
		if len(entries) > 1 && i == len(entries)-1 {
			left = 0 // avoid 6.12e-17 cos(pi/2) residual
		}
		// The owned ranking key is already in the Fari 3 layout.
		packed := e.key
		if a == alphabet16 {
			packed = make([]byte, a.packedSize(uint64(len(e.key))))
			for j, sym := range e.key {
				packed[j/2] |= sym << (4 * (j % 2))
			}
		}
		if uint64(len(e.key)) > steps {
			steps = uint64(len(e.key))
		}
		if len(packed) > math.MaxInt-packedBytes {
			return chordSpan{}, fmt.Errorf("chord %d: payload size overflows int", seen+1)
		}
		packedBytes += len(packed)
		voices[i] = chordVoiceSpan{
			packed:    packed,
			length:    uint32(len(e.key)),
			leftGain:  left,
			rightGain: right,
		}
	}
	return chordSpan{voices: voices, steps: steps, packedBytes: packedBytes}, nil
}

// AppendChord records the replies to one group send as a single simultaneous
// chord (up to limits.V1.ScoreVoices = 16 distinct non-empty words, ranked by
// descending singer count then lexicographically smallest Tokens), stepped
// symbol-by-symbol for max(1, max_v len(tokens_v)) pulses followed by one
// breath pulse. A rejected chord leaves the tape intact.
func (t *Tape) AppendChord(c Chord) error {
	cs, err := prepareChord(t.seen, c, t.alphabet)
	if err != nil {
		return err
	}
	if _, err := checkPulseAddition(t.pulses, cs.steps, t.unboundedPulses); err != nil {
		return err
	}
	if uint64(len(t.chords)) > math.MaxUint32 {
		return errors.New("score chord count overflows uint32")
	}
	if cs.packedBytes > math.MaxInt-len(t.payload)-t.chordBytes {
		return errors.New("score payload size overflows int")
	}
	t.chords = append(t.chords, cs)
	t.phrases = append(t.phrases, span{uint32(len(t.chords) - 1), chordVoice})
	t.chordBytes += cs.packedBytes
	t.pulses += cs.steps + 1
	t.seen++
	return nil
}

// AppendChord validates and immediately mixes one group-send chord to the
// underlying stream using bounded memory. A rejected chord writes no bytes.
func (s *Stream) AppendChord(c Chord) error {
	if s.closed {
		return errors.New("score stream is closed")
	}
	if s.err != nil {
		return s.err
	}
	cs, err := prepareChord(s.seen, c, alphabet16)
	if err != nil {
		return err
	}
	nextData, err := checkPulseAddition(s.pulses, cs.steps, true)
	if err != nil {
		return err
	}
	if _, err := streamEndOffset(s.baseOffset, rf64HeaderBytes, nextData); err != nil {
		return err
	}
	if err := s.m.renderChord(s.w, cs, alphabet16); err != nil {
		s.err = err
		return err
	}
	s.pulses += cs.steps + 1
	s.seen++
	return nil
}

func (m *mixer) renderChord(w io.Writer, cs chordSpan, a tapeAlphabet) error {
	var previousSoloZero bool
	for step := uint64(0); step < cs.steps; step++ {
		// A repeated unison zero has the same gain, pan and samples
		// throughout this chord once the previous notes have faded.
		soloZero := len(cs.voices) == 1 && m.active == 0 && a.symbol(cs.voices[0].packed, step) == 0
		if previousSoloZero && soloZero {
			if err := write(w, m.pcm); err != nil {
				return err
			}
			continue
		}
		previousSoloZero = soloZero
		for _, v := range cs.voices {
			if step >= uint64(v.length) {
				continue
			}
			// All choir voices share the singing reed timbre (slot 1) so
			// loudness scaling and constant-power stereo panning stay exact
			// across voices without duet-bleed or timbre RMS skew.
			for i, x := range m.startNote(1, a.symbol(v.packed, step)) {
				m.window[i][0] += v.leftGain * x
				m.window[i][1] += v.rightGain * x
			}
		}
		if err := m.flush(w); err != nil {
			return err
		}
	}
	return m.flush(w) // breath pulse
}
