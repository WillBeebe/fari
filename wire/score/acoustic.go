// Acoustic Fari is ordinary stereo PCM. All data, including framing, is played
// through the symbol alphabet. There are no private chunks or hidden bits.
package score

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

const (
	cellBytes         = notation.SamplesPerSymbol * stride
	magic             = "fari\x01"
	sourceHeaderBytes = len(magic) + 4 + sha256.Size
	glyphBase         = 256
)

type cell [cellBytes]byte

// One cell is either a pair of symbols spelling a byte or one literal glyph
// with an empty right channel. A sounding zero is distinct from silence.
var alphabet = sync.OnceValue(func() *[glyphBase + notation.MaxSymbol64 + 1]cell {
	table := new([glyphBase + notation.MaxSymbol64 + 1]cell)
	for k := range table {
		hi, lo := notation.ByteSymbols(byte(k))
		var right notation.Sound
		if k >= glyphBase {
			hi = uint16(k - glyphBase)
		} else {
			right, _ = notation.SoundOf(lo)
		}
		left, _ := notation.SoundOf(hi)
		for i := range left {
			binary.LittleEndian.PutUint16(table[k][i*stride:], uint16(left[i]))
			binary.LittleEndian.PutUint16(table[k][i*stride+2:], uint16(right[i]))
		}
	}
	return table
})

var inverseAlphabet = sync.OnceValue(func() map[cell]int {
	m := make(map[cell]int, glyphBase+notation.MaxSymbol64+1)
	for i, c := range alphabet() {
		m[c] = i
	}
	return m
})

func cellCount(s string) uint64 {
	var n uint64
	for len(s) > 0 {
		n++
		if _, ok := notation.Glyph(s); ok {
			s = s[4:]
		} else {
			s = s[1:]
		}
	}
	return n
}

func sourcePrefix(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	b := binary.LittleEndian.AppendUint32([]byte(magic), uint32(len(s)))
	return append(b, sum[:]...)
}

type cellWriter struct {
	w   io.Writer
	buf [64 * cellBytes]byte
	n   int
	err error
}

func (w *cellWriter) flush() error {
	if w.err == nil && w.n > 0 {
		w.err = write(w.w, w.buf[:w.n])
		w.n = 0
	}
	return w.err
}

func (w *cellWriter) emit(symbol int) {
	if w.err != nil {
		return
	}
	w.n += copy(w.buf[w.n:], alphabet()[symbol][:])
	if w.n == len(w.buf) {
		w.flush()
	}
}

func (w *cellWriter) raw(b []byte) {
	for _, v := range b {
		w.emit(int(v))
	}
}
func (w *cellWriter) number(n int) {
	var buf [binary.MaxVarintLen64]byte
	w.raw(binary.AppendUvarint(buf[:0], uint64(n)))
}
func (w *cellWriter) text(s string) {
	for len(s) > 0 && w.err == nil {
		if v, ok := notation.Glyph(s); ok {
			w.emit(glyphBase + int(v))
			s = s[4:]
		} else {
			w.emit(int(s[0]))
			s = s[1:]
		}
	}
}

// Accept precisely the RIFF/RF64 profiles the mixer emits. Never size an
// allocation from a WAV length. A source-only read need not scan the slow tape.
func openCells(r io.Reader) (*cellReader, error) {
	bad := errors.New("expected a Fari stereo PCM WAV")
	var h [rf64HeaderBytes]byte
	if _, err := io.ReadFull(r, h[:riffHeaderBytes]); err != nil {
		return nil, err
	}
	var size uint64
	var want bytes.Buffer
	switch string(h[:4]) {
	case "RIFF":
		size = uint64(binary.LittleEndian.Uint32(h[40:44]))
		if size > maxRIFFDataBytes {
			return nil, bad
		}
	case "RF64":
		if _, err := io.ReadFull(r, h[riffHeaderBytes:]); err != nil {
			return nil, err
		}
		size = binary.LittleEndian.Uint64(h[28:36])
		if size <= maxRIFFDataBytes {
			return nil, bad
		}
	default:
		return nil, bad
	}
	if header64(&want, size) != nil || !bytes.Equal(want.Bytes(), h[:want.Len()]) || size%cellBytes != 0 {
		return nil, bad
	}
	if s, ok := r.(io.Seeker); ok {
		pos, err := s.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, err
		}
		end, err := s.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, err
		}
		if _, err = s.Seek(pos, io.SeekStart); err != nil {
			return nil, err
		}
		if end < pos || uint64(end-pos) != size {
			return nil, errors.New("Fari WAV length mismatch")
		}
	}
	return &cellReader{r: bufio.NewReaderSize(r, 64*cellBytes), remaining: size / cellBytes}, nil
}

type cellReader struct {
	r         *bufio.Reader
	buf       cell
	remaining uint64
}

func (r *cellReader) next() (int, error) {
	if r.remaining == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if _, err := io.ReadFull(r.r, r.buf[:]); err != nil {
		return 0, err
	}
	r.remaining--
	v, ok := inverseAlphabet()[r.buf]
	if !ok {
		return 0, errors.New("unrecognized Fari PCM cell")
	}
	return v, nil
}
func (r *cellReader) ReadByte() (byte, error) {
	v, err := r.next()
	if err != nil {
		return 0, err
	}
	if v >= glyphBase {
		return 0, errors.New("unexpected glyph in acoustic framing")
	}
	return byte(v), nil
}
func (r *cellReader) number(max int) (int, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return 0, err
	}
	if n > uint64(max) {
		return 0, fmt.Errorf("acoustic field exceeds %d", max)
	}
	return int(n), nil
}

func (r *cellReader) text(n int) ([]byte, error) {
	var b []byte
	for len(b) < n {
		v, err := r.next()
		if err != nil {
			return nil, err
		}
		if v < glyphBase {
			b = append(b, byte(v))
		} else {
			k := byte(v - glyphBase)
			b = append(b, '<', '0'+k/10, '0'+k%10, '>')
		}
	}
	if len(b) != n {
		return nil, errors.New("glyph crosses acoustic field boundary")
	}
	return b, nil
}

func (r *cellReader) source() ([]byte, error) {
	var h [sourceHeaderBytes]byte
	for i := range h {
		v, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		h[i] = v
	}
	n := binary.LittleEndian.Uint32(h[len(magic):])
	if string(h[:len(magic)]) != magic || n == 0 || n > uint32(limits.V1.SourceBytes) {
		return nil, errors.New("invalid acoustic source header")
	}
	src, err := r.text(int(n))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(src)
	if !bytes.Equal(sum[:], h[len(magic)+4:]) {
		return nil, errors.New("Fari source checksum mismatch")
	}
	return src, nil
}

// ReadSource recovers the exact bytes from an unmodified recording. The
// checksum detects errors, it does not authenticate code. Compile as untrusted
// input. This operation ignores any run events and sustained audio.
func ReadSource(r io.Reader) ([]byte, error) {
	cells, err := openCells(r)
	if err != nil {
		return nil, err
	}
	return cells.source()
}

// ReadPerformance decodes both the score and the ordered execution events.
// Events describe a run. They carry no signatures or authority.
func ReadPerformance(r io.Reader) ([]byte, []Event, error) {
	cells, err := openCells(r)
	if err != nil {
		return nil, nil, err
	}
	src, err := cells.source()
	if err != nil {
		return nil, nil, err
	}
	count, err := cells.number(maxEvents)
	if err != nil {
		return nil, nil, err
	}
	var events []Event
	for range count {
		n, err := cells.number(maxEventFields)
		if err != nil {
			return nil, nil, err
		}
		var event Event
		for i := 0; i <= n; i++ {
			size, err := cells.number(limits.V1.SourceBytes)
			if err != nil {
				return nil, nil, err
			}
			b, err := cells.text(size)
			if err != nil {
				return nil, nil, err
			}
			if i == 0 {
				event.Kind = string(b)
			} else {
				event.Fields = append(event.Fields, string(b))
			}
		}
		events = append(events, event)
	}
	return src, events, nil
}
