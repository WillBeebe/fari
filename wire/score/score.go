// Package score spells source and run events in reversible Fari audio and
// renders the slower duet or choir of verified speech.
package score

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// Phrase holds one received frame. End must carry the entire assembled stream.
type Phrase struct {
	From   string
	Kind   string
	Tokens []uint16
}

const (
	rate             = notation.SampleRate
	pulse            = rate * 3 / 10 // 300 ms
	channels         = 2
	stride           = channels * 2 // 16-bit PCM
	ring             = 4            // including the attack pulse
	maxPulses        = 8192
	riffHeaderBytes  = 44
	rf64HeaderBytes  = 80
	rf64DS64BodySize = 28
	maxRIFFDataBytes = uint64(math.MaxUint32) - 36
	shiftBufBytes    = 1 << 20
	chordVoice       = 255
)

// Render writes a stereo PCM WAV. 00 sounds a damped C3 and 01–15 ascend
// from D3 to D5 in D Dorian. The left handset plucks, the right sings.
// These listening conventions assign no meanings to symbols on the wire.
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

// Tape stores completed speech. Fari 1 and 2 pack two symbols per byte,
// even across phrase boundaries. Fari 3 stores one symbol per byte. The
// zero value enforces v0 limits and is ready for use. Do not copy an active Tape.
type Tape struct {
	payload               []byte
	phrases               []span
	chords                []chordSpan
	chordBytes            int
	symbols, pulses, seen uint64
	unboundedPulses       bool
	alphabet              tapeAlphabet
}

// NewTape returns a 16-symbol tape. When lim exceeds v0 stream/ticket
// bounds (such as limits.V1), long recordings past maxPulses are permitted and
// emit RF64 once audio data exceeds 32-bit RIFF size.
func NewTape(lim limits.Limits) *Tape {
	unbounded := lim.StreamSymbols > limits.V0.StreamSymbols ||
		lim.Tickets > limits.V0.Tickets ||
		lim.Actors > limits.V0.Actors ||
		lim.ScoreVoices > limits.V0.ScoreVoices
	return &Tape{unboundedPulses: unbounded}
}

// NewTape64 records Fari 3 symbols 00–63 with the v1 score bounds.
// Symbols 16–63 continue above the original scale in quarter-tone steps.
func NewTape64() *Tape {
	t := NewTape(limits.V1)
	t.alphabet = alphabet64
	return t
}

type tapeAlphabet uint8

const (
	alphabet16 tapeAlphabet = iota
	alphabet64
)

func (a tapeAlphabet) maxSymbol() uint16 {
	if a == alphabet64 {
		return notation.MaxSymbol64
	}
	return notation.MaxSymbol
}

func (a tapeAlphabet) packedSize(n uint64) uint64 {
	if a == alphabet64 {
		return n
	}
	return (n + 1) / 2
}

func (a tapeAlphabet) symbol(data []byte, i uint64) uint16 {
	if a == alphabet64 {
		return uint16(data[i])
	}
	return uint16(data[i/2] >> (4 * (i % 2)) & 15)
}

type span struct {
	count uint32
	voice uint8
}

// PayloadBytes excludes phrase metadata, slice capacity and playback scratch.
func (t *Tape) PayloadBytes() int { return len(t.payload) + t.chordBytes }

// Reset releases the packed score and metadata for collection while keeping the
// configured alphabet and limit mode intact.
func (t *Tape) Reset() {
	*t = Tape{unboundedPulses: t.unboundedPulses, alphabet: t.alphabet}
}

func validatePhrase(seen uint64, p Phrase, a tapeAlphabet) (uint8, uint64, error) {
	var voice uint8
	if p.From == "b" {
		voice = 1
	} else if p.From != "a" {
		return 0, 0, fmt.Errorf("phrase %d: unknown handset %q", seen+1, p.From)
	}
	if uint64(len(p.Tokens)) > math.MaxUint32 {
		return 0, 0, fmt.Errorf("phrase %d: %d symbols exceeds 32-bit phrase length", seen+1, len(p.Tokens))
	}
	for _, symbol := range p.Tokens {
		if symbol > a.maxSymbol() {
			return 0, 0, fmt.Errorf("phrase %d: symbol %d outside 00–%d", seen+1, symbol, a.maxSymbol())
		}
	}
	n := uint64(max(1, len(p.Tokens)))
	return voice, n, nil
}

func totalDataBytes(pulses uint64) (uint64, error) {
	if pulses == 0 {
		return 0, nil
	}
	const beatBytes = uint64(pulse * stride)
	if pulses > math.MaxUint64-uint64(ring-2) {
		return 0, errors.New("score pulse count overflows uint64")
	}
	beats := pulses + uint64(ring-2)
	if beats > (math.MaxUint64-uint64(rf64HeaderBytes-8))/beatBytes {
		return 0, errors.New("score byte size overflows uint64")
	}
	return beats * beatBytes, nil
}

func checkPulseAddition(cur, n uint64, unbounded bool) (uint64, error) {
	if !unbounded {
		if cur > uint64(maxPulses)-uint64(ring-1) || n > uint64(maxPulses)-uint64(ring-1)-cur {
			return 0, fmt.Errorf("score exceeds %d pulses", maxPulses)
		}
		return 0, nil
	}
	if n > math.MaxUint64-1 || n+1 > math.MaxUint64-cur {
		return 0, errors.New("score pulse count overflows uint64")
	}
	return totalDataBytes(cur + n + 1)
}

// Append copies one completed phrase. A rejected phrase leaves the tape intact.
func (t *Tape) Append(p Phrase) error {
	if p.Kind == "part" || p.Kind == "cancel" {
		t.seen++
		return nil
	}
	voice, n, err := validatePhrase(t.seen, p, t.alphabet)
	if err != nil {
		return err
	}
	if _, err := checkPulseAddition(t.pulses, n, t.unboundedPulses); err != nil {
		return err
	}

	nextSymbols := t.symbols + uint64(len(p.Tokens))
	packed := t.alphabet.packedSize(nextSymbols)
	if packed > uint64(math.MaxInt-t.chordBytes) {
		return errors.New("score payload size overflows int")
	}
	size := int(packed)
	if size > len(t.payload) {
		t.payload = append(t.payload, make([]byte, size-len(t.payload))...)
	}
	if t.alphabet == alphabet64 {
		for i, symbol := range p.Tokens {
			t.payload[int(t.symbols)+i] = byte(symbol)
		}
	} else {
		for i, symbol := range p.Tokens {
			pos := t.symbols + uint64(i)
			t.payload[pos/2] |= byte(symbol) << (4 * (pos % 2))
		}
	}
	t.symbols = nextSymbols
	t.phrases = append(t.phrases, span{uint32(len(p.Tokens)), voice})
	t.pulses += n + 1 // at least one pulse plus a breath
	t.seen++
	return nil
}

// Render streams one pulse at a time. Playback never consumes the tape.
func (t *Tape) Render(w io.Writer) error {
	dataBytes, err := totalDataBytes(t.pulses)
	if err != nil {
		return err
	}
	if err := header64(w, dataBytes); err != nil {
		return err
	}
	return t.renderPCM(w)
}

func (t *Tape) renderPCM(w io.Writer) error {
	if t.pulses == 0 {
		return nil
	}
	m := newMixer()
	var i uint64
	for _, p := range t.phrases {
		if p.voice == chordVoice {
			if err := m.renderChord(w, t.chords[p.count], t.alphabet); err != nil {
				return err
			}
			continue
		}
		for range p.count {
			if err := m.beat(w, int(p.voice), t.alphabet.symbol(t.payload, i)); err != nil {
				return err
			}
			i++
		}
		if p.count == 0 {
			if err := m.flush(w); err != nil {
				return err
			}
		}
		if err := m.flush(w); err != nil {
			return err
		}
	}
	for range ring - 2 {
		if err := m.flush(w); err != nil {
			return err
		}
	}
	return nil
}

// Stream writes completed phrases incrementally to a seekable output using
// bounded memory, finalizing a RIFF (short) or RF64 (>4 GiB) header on Close.
type Stream struct {
	w               io.WriteSeeker
	baseOffset      int64
	rf64Placeholder bool
	alphabet        tapeAlphabet
	m               mixer
	symbols         uint64
	pulses          uint64
	seen            uint64
	closed          bool
	err             error
}

// NewStream opens an incremental audio stream. Short scores (up to the 32-bit
// RIFF limit) produce output byte-identical to Render. Scores crossing 4 GiB
// upgrade to RF64 in-place when w also implements io.ReaderAt (or io.ReadSeeker);
// otherwise Close rejects clearly instead of wrapping sizes. Use NewRF64Stream
// for forward-only seekable writers that cannot be read back for header expansion.
func NewStream(w io.WriteSeeker) (*Stream, error) {
	return openStream(w, false, alphabet16)
}

// NewRF64Stream opens an incremental audio stream that reserves an 80-byte
// RIFF+JUNK placeholder upfront so scores exceeding 4 GiB patch in-place to RF64
// on Close using only io.WriteSeeker (no reads or data shifting required).
func NewRF64Stream(w io.WriteSeeker) (*Stream, error) {
	return openStream(w, true, alphabet16)
}

// NewStream64 opens an incremental Fari 3 audio stream supporting symbols 00–63.
func NewStream64(w io.WriteSeeker) (*Stream, error) {
	return openStream(w, false, alphabet64)
}

// NewRF64Stream64 opens an incremental Fari 3 audio stream supporting symbols 00–63
// with an 80-byte RIFF+JUNK placeholder upfront for >4 GiB recordings.
func NewRF64Stream64(w io.WriteSeeker) (*Stream, error) {
	return openStream(w, true, alphabet64)
}

func openStream(w io.WriteSeeker, rf64Placeholder bool, a tapeAlphabet) (*Stream, error) {
	if w == nil {
		return nil, errors.New("missing score stream writer")
	}
	base, err := w.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	if rf64Placeholder {
		var h [rf64HeaderBytes]byte
		fillRIFFJunkHeader(&h, 0)
		if err := write(w, h[:]); err != nil {
			return nil, err
		}
	} else {
		var h [riffHeaderBytes]byte
		fillRIFFHeader(&h, 0)
		if err := write(w, h[:]); err != nil {
			return nil, err
		}
	}
	return &Stream{
		w:               w,
		baseOffset:      base,
		rf64Placeholder: rf64Placeholder,
		alphabet:        a,
		m:               newMixer(),
	}, nil
}

func streamEndOffset(base, hdrLen int64, dataBytes uint64) (int64, error) {
	if base < 0 || hdrLen < 0 || uint64(base) > uint64(math.MaxInt64)-uint64(hdrLen) ||
		dataBytes > uint64(math.MaxInt64)-uint64(hdrLen)-uint64(base) {
		return 0, errors.New("score stream offset overflows int64")
	}
	return base + hdrLen + int64(dataBytes), nil
}

// Append validates and immediately mixes one completed phrase to the underlying
// stream. A rejected phrase writes no audio bytes.
func (s *Stream) Append(p Phrase) error {
	if s.closed {
		return errors.New("score stream is closed")
	}
	if s.err != nil {
		return s.err
	}
	if p.Kind == "part" || p.Kind == "cancel" {
		s.seen++
		return nil
	}
	voice, n, err := validatePhrase(s.seen, p, s.alphabet)
	if err != nil {
		return err
	}
	if n+1 > math.MaxUint64-s.pulses {
		return errors.New("score pulse count overflows uint64")
	}
	nextData, err := totalDataBytes(s.pulses + n + 1)
	if err != nil {
		return err
	}
	if _, err := streamEndOffset(s.baseOffset, rf64HeaderBytes, nextData); err != nil {
		return err
	}

	for _, symbol := range p.Tokens {
		if err := s.m.beat(s.w, int(voice), symbol); err != nil {
			s.err = err
			return err
		}
	}
	if len(p.Tokens) == 0 {
		if err := s.m.flush(s.w); err != nil {
			s.err = err
			return err
		}
	}
	if err := s.m.flush(s.w); err != nil {
		s.err = err
		return err
	}
	s.symbols += uint64(len(p.Tokens))
	s.pulses += n + 1
	s.seen++
	return nil
}

// Close flushes trailing release beats and writes the final RIFF or RF64 header.
func (s *Stream) Close() error {
	if s.closed {
		return s.err
	}
	s.closed = true
	if s.err != nil {
		return s.err
	}
	if s.pulses > 0 {
		for range ring - 2 {
			if err := s.m.flush(s.w); err != nil {
				s.err = err
				return err
			}
		}
	}
	dataBytes, err := totalDataBytes(s.pulses)
	if err != nil {
		s.err = err
		return err
	}

	var hdrLen int64
	if s.rf64Placeholder {
		hdrLen = rf64HeaderBytes
	} else if dataBytes <= maxRIFFDataBytes {
		hdrLen = riffHeaderBytes
	} else {
		hdrLen = rf64HeaderBytes
	}
	endOff, err := streamEndOffset(s.baseOffset, hdrLen, dataBytes)
	if err != nil {
		s.err = err
		return err
	}

	if s.rf64Placeholder {
		if _, err := s.w.Seek(s.baseOffset, io.SeekStart); err != nil {
			s.err = err
			return err
		}
		var h [rf64HeaderBytes]byte
		if dataBytes > uint64(math.MaxUint32)-uint64(rf64HeaderBytes-8) {
			fillRF64Header(&h, dataBytes)
		} else {
			fillRIFFJunkHeader(&h, uint32(dataBytes))
		}
		if err := write(s.w, h[:]); err != nil {
			s.err = err
			return err
		}
	} else if dataBytes <= maxRIFFDataBytes {
		if _, err := s.w.Seek(s.baseOffset, io.SeekStart); err != nil {
			s.err = err
			return err
		}
		var h [riffHeaderBytes]byte
		fillRIFFHeader(&h, uint32(dataBytes))
		if err := write(s.w, h[:]); err != nil {
			s.err = err
			return err
		}
	} else {
		if err := s.upgradeRIFFToRF64(dataBytes); err != nil {
			s.err = err
			return err
		}
	}

	if _, err := s.w.Seek(endOff, io.SeekStart); err != nil {
		s.err = err
		return err
	}
	return nil
}

func (s *Stream) upgradeRIFFToRF64(dataBytes uint64) error {
	rs, hasRS := s.w.(io.ReadSeeker)
	ra, hasRA := s.w.(io.ReaderAt)
	if !hasRS && !hasRA {
		return fmt.Errorf("score data (%d bytes) exceeds 32-bit RIFF limit (%d bytes); use NewRF64Stream or an io.ReadWriteSeeker", dataBytes, maxRIFFDataBytes)
	}
	const gap = int64(rf64HeaderBytes - riffHeaderBytes) // 36 bytes
	buf := make([]byte, shiftBufBytes)
	rem := dataBytes
	for rem > 0 {
		chunk := min(uint64(len(buf)), rem)
		srcOff := s.baseOffset + riffHeaderBytes + int64(rem-chunk)
		if hasRS {
			if _, err := rs.Seek(srcOff, io.SeekStart); err != nil {
				return err
			}
			if _, err := io.ReadFull(rs, buf[:chunk]); err != nil {
				return err
			}
		} else {
			if err := readAtFull(ra, buf[:chunk], srcOff); err != nil {
				return err
			}
		}
		if _, err := s.w.Seek(srcOff+gap, io.SeekStart); err != nil {
			return err
		}
		if err := write(s.w, buf[:chunk]); err != nil {
			return err
		}
		rem -= chunk
	}
	if _, err := s.w.Seek(s.baseOffset, io.SeekStart); err != nil {
		return err
	}
	var h [rf64HeaderBytes]byte
	fillRF64Header(&h, dataBytes)
	return write(s.w, h[:])
}

func readAtFull(ra io.ReaderAt, buf []byte, off int64) error {
	for done := 0; done < len(buf); {
		n, err := ra.ReadAt(buf[done:], off+int64(done))
		done += n
		if err != nil {
			if err == io.EOF && done == len(buf) {
				return nil
			}
			return err
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

type mixer struct {
	// Only two timbres are synthesized. Choir voices share the reed,
	// and a waveform is allocated only on first use.
	notes    [channels][notation.MaxSymbol64 + 1][]float64
	window   [][channels]float64
	pcm      []byte
	silence  []byte
	soloZero [channels][]byte
	active   int
}

func newMixer() mixer {
	return mixer{
		window:  make([][channels]float64, ring*pulse),
		pcm:     make([]byte, pulse*stride),
		silence: make([]byte, pulse*stride),
	}
}

const reflection = rate * 67 / 1000

func (m *mixer) startNote(voice int, symbol uint16) []float64 {
	if symbol == 0 {
		m.active = max(m.active, 1) // never cut off a previous note's release
	} else {
		m.active = ring
	}
	n := &m.notes[voice][symbol]
	if *n == nil {
		*n = tone(voice, symbol)
	}
	return *n
}

func (m *mixer) beat(w io.Writer, voice int, symbol uint16) error {
	// A zero and its reflection fit in one pulse. Reuse the mixed samples
	// only when there is no earlier note ringing through this beat.
	isolated := symbol == 0 && m.active == 0
	if isolated && m.soloZero[voice] != nil {
		return write(w, m.soloZero[voice])
	}
	for i, x := range m.startNote(voice, symbol) {
		m.window[i][voice] += x
		m.window[i][1-voice] += 0.62 * x
		m.window[i+reflection][1-voice] += 0.13 * x
	}
	if err := m.flush(w); err != nil {
		return err
	}
	if isolated {
		m.soloZero[voice] = bytes.Clone(m.pcm)
	}
	return nil
}

func (m *mixer) flush(w io.Writer) error {
	if m.active == 0 {
		if len(m.silence) == 0 {
			m.silence = make([]byte, pulse*stride)
		}
		return write(w, m.silence)
	}
	m.active--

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
	hz, _ := notation.Frequency(symbol) // mixer input has already been validated
	length := ring*pulse - reflection
	if symbol == 0 {
		length = pulse - reflection
	}
	buf := make([]float64, length)
	for j := range buf {
		t := float64(j) / rate
		p := 2 * math.Pi * hz * t
		fade := min(1, float64(len(buf)-1-j)/(rate*0.08))
		if symbol == 0 {
			fade *= math.Exp(-10 * t)
		}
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

func fillFmtChunk(dst []byte) {
	le := binary.LittleEndian
	copy(dst[0:], "fmt ")
	le.PutUint32(dst[4:], 16)
	le.PutUint16(dst[8:], 1)
	le.PutUint16(dst[10:], channels)
	le.PutUint32(dst[12:], rate)
	le.PutUint32(dst[16:], rate*stride)
	le.PutUint16(dst[20:], stride)
	le.PutUint16(dst[22:], 16)
}

func fillRIFFHeader(h *[riffHeaderBytes]byte, dataBytes uint32) {
	le := binary.LittleEndian
	copy(h[0:], "RIFF")
	le.PutUint32(h[4:], dataBytes+36)
	copy(h[8:], "WAVE")
	fillFmtChunk(h[12:36])
	copy(h[36:], "data")
	le.PutUint32(h[40:], dataBytes)
}

func fillRIFFJunkHeader(h *[rf64HeaderBytes]byte, dataBytes uint32) {
	le := binary.LittleEndian
	copy(h[0:], "RIFF")
	le.PutUint32(h[4:], dataBytes+uint32(rf64HeaderBytes-8))
	copy(h[8:], "WAVE")
	copy(h[12:], "JUNK")
	le.PutUint32(h[16:], rf64DS64BodySize)
	clear(h[20:48])
	fillFmtChunk(h[48:72])
	copy(h[72:], "data")
	le.PutUint32(h[76:], dataBytes)
}

func fillRF64Header(h *[rf64HeaderBytes]byte, dataBytes uint64) {
	le := binary.LittleEndian
	copy(h[0:], "RF64")
	le.PutUint32(h[4:], math.MaxUint32)
	copy(h[8:], "WAVE")
	copy(h[12:], "ds64")
	le.PutUint32(h[16:], rf64DS64BodySize)
	le.PutUint64(h[20:], dataBytes+uint64(rf64HeaderBytes-8))
	le.PutUint64(h[28:], dataBytes)
	le.PutUint64(h[36:], dataBytes/uint64(stride))
	le.PutUint32(h[44:], 0)
	fillFmtChunk(h[48:72])
	copy(h[72:], "data")
	le.PutUint32(h[76:], math.MaxUint32)
}

func header(w io.Writer, size int) error {
	if size < 0 {
		return errors.New("negative WAVE size")
	}
	return header64(w, uint64(size))
}

func header64(w io.Writer, dataBytes uint64) error {
	if dataBytes <= maxRIFFDataBytes {
		var h [riffHeaderBytes]byte
		fillRIFFHeader(&h, uint32(dataBytes))
		return write(w, h[:])
	}
	if dataBytes > math.MaxUint64-uint64(rf64HeaderBytes-8) {
		return errors.New("score size overflows 64-bit RF64")
	}
	var h [rf64HeaderBytes]byte
	fillRF64Header(&h, dataBytes)
	return write(w, h[:])
}

func write(w io.Writer, buf []byte) error {
	n, err := w.Write(buf)
	if err == nil && n != len(buf) {
		return io.ErrShortWrite
	}
	return err
}
