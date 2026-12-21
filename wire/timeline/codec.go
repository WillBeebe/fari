// Package timeline stores bounded blocks of time-ordered Fari sensory events.
package timeline

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"

	"github.com/WillBeebe/fari/wire/limits"
)

// MaxBlock bounds the allocation an untrusted v0 (Fari 1) count can request.
var MaxBlock = limits.V0.MemoryPageRows

// MaxBlockV1 bounds the allocation an untrusted v1 (Fari 2) count can request.
var MaxBlockV1 = limits.V1.MemoryPageRows

// Event records a nanosecond timestamp, two application-defined symbols, and
// a finite confidence between zero and one. Even the sign of zero is preserved.
type Event struct {
	Time, Observation, Decision uint64
	Confidence                  float64
}

var (
	errEvent  = errors.New("invalid timeline timestamp or confidence")
	errSize   = fmt.Errorf("expected 1 to %d events", MaxBlock)
	errSizeV1 = fmt.Errorf("expected 0 to %d events", MaxBlockV1)
	errBlock  = errors.New("invalid or noncanonical timeline block")
)

func (e Event) valid() bool {
	return e.Time <= math.MaxInt64 && e.Confidence >= 0 && e.Confidence <= 1
}

// Raw returns the canonical interleaved little-endian representation.
func Raw(events []Event) []byte {
	buf := make([]byte, len(events)*32)
	for i, e := range events {
		dst := buf[i*32:][:32]
		binary.LittleEndian.PutUint64(dst, e.Time)
		binary.LittleEndian.PutUint64(dst[8:], e.Observation)
		binary.LittleEndian.PutUint64(dst[16:], e.Decision)
		binary.LittleEndian.PutUint64(dst[24:], math.Float64bits(e.Confidence))
	}
	return buf
}

// ParseRaw reads one or more raw events. Encode checks time order within
// each independently framed block.
func ParseRaw(raw []byte) ([]Event, error) {
	if len(raw) == 0 || len(raw)%32 != 0 {
		return nil, errors.New("expected whole 32-byte timeline events")
	}
	events := make([]Event, len(raw)/32)
	for i := range events {
		src := raw[i*32:][:32]
		e := Event{
			Time:        binary.LittleEndian.Uint64(src),
			Observation: binary.LittleEndian.Uint64(src[8:]),
			Decision:    binary.LittleEndian.Uint64(src[16:]),
			Confidence:  math.Float64frombits(binary.LittleEndian.Uint64(src[24:])),
		}
		if !e.valid() {
			return nil, errEvent
		}
		events[i] = e
	}
	return events, nil
}

// The pending bits occupy the low end of word, oldest first. All callers
// supply values that fit n bits. Flushing a word discards any higher bits.
type bitWriter struct {
	dst  []byte
	word uint64
	used uint
}

func (w *bitWriter) put(v uint64, n uint) {
	total := w.used + n
	if total < 64 {
		w.word = w.word<<n | v
		w.used = total
		return
	}
	spill := total - 64
	w.dst = binary.BigEndian.AppendUint64(w.dst, w.word<<(n-spill)|v>>spill)
	w.word, w.used = v, spill
}

func (w *bitWriter) finish() []byte {
	if w.used != 0 {
		var last [8]byte
		binary.BigEndian.PutUint64(last[:], w.word<<(64-w.used))
		w.dst = append(w.dst, last[:(w.used+7)/8]...)
	}
	return w.dst
}

// A reader loads each full 64-bit word once. A failed refill poisons the
// block, so a zero-filled suffix can never turn truncation into success.
type bitReader struct {
	src  []byte
	word uint64
	left uint
	bad  bool
}

func (r *bitReader) take(n uint) uint64 {
	if n > r.left {
		return r.refill(n)
	}
	v := r.word >> (64 - n)
	r.word <<= n
	r.left -= n
	return v
}

func (r *bitReader) refill(n uint) uint64 {
	x := r.word >> (64 - n)
	need := n - r.left
	if len(r.src) >= 8 {
		r.word = binary.BigEndian.Uint64(r.src)
		r.src = r.src[8:]
		r.left = 64
	} else {
		r.left = uint(len(r.src)) * 8
		if need > r.left {
			r.bad = true
			return 0
		}
		var tail [8]byte
		copy(tail[:], r.src)
		r.src = nil
		r.word = binary.BigEndian.Uint64(tail[:])
	}
	x |= r.word >> (64 - need)
	r.word <<= need
	r.left -= need
	return x
}

func (w *bitWriter) clock(d int64, v2 bool) {
	switch {
	case d == 0:
		w.put(0, 1)
	case d >= -64 && d < 64:
		w.put(2<<7|uint64(d)&127, 9)
	case d >= -256 && d < 256:
		w.put(6<<9|uint64(d)&511, 12)
	case d >= -2048 && d < 2048:
		w.put(14<<12|uint64(d)&4095, 16)
	default:
		w.put(15, 4)
		if !v2 {
			w.put(uint64(d), 64)
			return
		}
		z := uint64(d)<<1 ^ uint64(d>>63)
		n := uint(bits.Len64(z))
		w.put(uint64(n-1), 6)
		w.put(z, n)
	}
}

func (r *bitReader) clock(v2 bool) int64 {
	if r.take(1) == 0 {
		return 0
	}
	var width uint
	var shorter int64
	switch {
	case r.take(1) == 0:
		width = 7
	case r.take(1) == 0:
		width, shorter = 9, 64
	case r.take(1) == 0:
		width, shorter = 12, 256
	default:
		if v2 {
			n := uint(r.take(6)) + 1
			z := r.take(n)
			d := int64(z>>1) ^ -int64(z&1)
			if z>>(n-1) == 0 || (d >= -2048 && d < 2048) {
				r.bad = true
			}
			return d
		}
		width, shorter = 64, 2048
	}
	d := int64(r.take(width)<<(64-width)) >> (64 - width)
	if d == 0 || (d >= -shorter && d < shorter) {
		r.bad = true
	}
	return d
}

type window struct{ lead, tail, width uint }

func significant(x uint64) window {
	lead, tail := uint(bits.LeadingZeros64(x)), uint(bits.TrailingZeros64(x))
	return window{lead, tail, 64 - lead - tail}
}

// A new window costs twelve metadata bits. Prefer reuse on ties.
func (old window) covers(next window) bool {
	return old.width != 0 && old.lead <= next.lead && old.tail <= next.tail && old.width <= 12+next.width
}

func (w *bitWriter) xor(x uint64, prev *window) {
	if x == 0 {
		w.put(0, 1)
		return
	}
	curr := significant(x)
	if prev.covers(curr) {
		w.put(2, 2)
		w.put(x>>prev.tail, prev.width)
		return
	}
	w.put(3<<12|uint64(curr.lead)<<6|uint64(curr.width-1), 14)
	w.put(x>>curr.tail, curr.width)
	*prev = curr
}

func (r *bitReader) xor(prev *window) uint64 {
	if r.take(1) == 0 {
		return 0
	}
	if r.take(1) == 0 {
		if prev.width == 0 {
			r.bad = true
			return 0
		}
		v := r.take(prev.width) << prev.tail
		if v == 0 || !prev.covers(significant(v)) {
			r.bad = true
		}
		return v
	}
	header := r.take(12)
	lead, width := uint(header>>6), uint(header&63)+1
	if lead+width > 64 {
		r.bad = true
		return 0
	}
	curr := window{lead, 64 - lead - width, width}
	v := r.take(width)
	if v&1 == 0 || v>>(width-1) == 0 || prev.covers(curr) {
		r.bad = true
	}
	*prev = curr
	return v << curr.tail
}

// Encode applies delta-of-delta time coding and three independent XOR
// windows. Each block begins with a verbatim event and resets the windows.
func Encode(events []Event) ([]byte, error) { return encode(events, false, false) }

// EncodeV2 changes only the time escape, storing its exact zigzag width.
func EncodeV2(events []Event) ([]byte, error) { return encode(events, true, false) }

// EncodeV3 encodes a Fari 2 (limits.V1.MemoryPageRows) block using a big-endian
// uint32 row count (0..MaxBlockV1) to avoid uint16 overflow at 65,536, followed
// by the same verbatim first event and V2 zigzag time-escape bitstream when
// non-empty. An empty block is encoded as four zero bytes.
func EncodeV3(events []Event) ([]byte, error) { return encode(events, true, true) }

// encodeOrRaw selects Gorilla (FTM2/FTM3) or Raw (FTR1/FTR2) in one pass,
// bailing out of Gorilla bit-packing as soon as output reaches 32*len(events).
func encodeOrRaw(events []Event, wide bool) (version string, blob []byte, err error) {
	version, rawVersion := "FTM2", "FTR1"
	countSize := 2
	if wide {
		version, rawVersion = "FTM3", "FTR2"
		if len(events) > MaxBlockV1 {
			return "", nil, errSizeV1
		}
		if len(events) == 0 {
			return version, make([]byte, 4), nil
		}
		countSize = 4
	} else if len(events) == 0 || len(events) > MaxBlock {
		return "", nil, errSize
	}
	prev := events[0]
	if !prev.valid() {
		return "", nil, errEvent
	}
	// A single event's Gorilla header (34 or 36 bytes) always exceeds 32 raw bytes.
	if len(events) == 1 {
		return rawVersion, Raw(events), nil
	}
	rawLimit := 32 * len(events)
	hdr := countSize + 32
	buf := make([]byte, hdr, min(rawLimit, hdr+(len(events)-1)*8))
	if wide {
		binary.BigEndian.PutUint32(buf, uint32(len(events)))
	} else {
		binary.BigEndian.PutUint16(buf, uint16(len(events)))
	}
	binary.BigEndian.PutUint64(buf[countSize:], prev.Time)
	binary.BigEndian.PutUint64(buf[countSize+8:], prev.Observation)
	binary.BigEndian.PutUint64(buf[countSize+16:], prev.Decision)
	binary.BigEndian.PutUint64(buf[countSize+24:], math.Float64bits(prev.Confidence))
	w := bitWriter{dst: buf}
	var obs, decision, confidence window
	var lastDelta int64
	for i := 1; i < len(events); i++ {
		e := events[i]
		if !e.valid() || e.Time < prev.Time {
			return "", nil, errEvent
		}
		if len(w.dst)+int((w.used+7)/8) >= rawLimit {
			for j := i + 1; j < len(events); j++ {
				if !events[j].valid() || events[j].Time < e.Time {
					return "", nil, errEvent
				}
				e = events[j]
			}
			return rawVersion, Raw(events), nil
		}
		delta := int64(e.Time - prev.Time)
		if i == 1 {
			w.put(uint64(delta), 63)
		} else {
			w.clock(delta-lastDelta, true)
		}
		lastDelta = delta
		w.xor(e.Observation^prev.Observation, &obs)
		w.xor(e.Decision^prev.Decision, &decision)
		w.xor(math.Float64bits(e.Confidence)^math.Float64bits(prev.Confidence), &confidence)
		prev = e
	}
	blob = w.finish()
	if len(blob) >= rawLimit {
		return rawVersion, Raw(events), nil
	}
	return version, blob, nil
}

func encode(events []Event, v2, wide bool) ([]byte, error) {
	countSize := 2
	if wide {
		if len(events) > MaxBlockV1 {
			return nil, errSizeV1
		}
		if len(events) == 0 {
			return make([]byte, 4), nil
		}
		countSize = 4
	} else if len(events) == 0 || len(events) > MaxBlock {
		return nil, errSize
	}
	prev := events[0]
	if !prev.valid() {
		return nil, errEvent
	}
	hdr := countSize + 32
	buf := make([]byte, hdr, hdr+(len(events)-1)*8)
	if wide {
		binary.BigEndian.PutUint32(buf, uint32(len(events)))
	} else {
		binary.BigEndian.PutUint16(buf, uint16(len(events)))
	}
	binary.BigEndian.PutUint64(buf[countSize:], prev.Time)
	binary.BigEndian.PutUint64(buf[countSize+8:], prev.Observation)
	binary.BigEndian.PutUint64(buf[countSize+16:], prev.Decision)
	binary.BigEndian.PutUint64(buf[countSize+24:], math.Float64bits(prev.Confidence))
	w := bitWriter{dst: buf}
	var obs, decision, confidence window
	var lastDelta int64
	for i := 1; i < len(events); i++ {
		e := events[i]
		if !e.valid() || e.Time < prev.Time {
			return nil, errEvent
		}
		delta := int64(e.Time - prev.Time)
		if i == 1 {
			w.put(uint64(delta), 63)
		} else {
			w.clock(delta-lastDelta, v2)
		}
		lastDelta = delta
		w.xor(e.Observation^prev.Observation, &obs)
		w.xor(e.Decision^prev.Decision, &decision)
		w.xor(math.Float64bits(e.Confidence)^math.Float64bits(prev.Confidence), &confidence)
		prev = e
	}
	return w.finish(), nil
}

// Decode accepts exactly one complete canonical block with zero padding.
func Decode(buf []byte) ([]Event, error) { return decode(buf, false, false) }

// DecodeV2 decodes the variable-width time escape. The caller must know
// the block version: the outer container carries the version marker.
func DecodeV2(buf []byte) ([]Event, error) { return decode(buf, true, false) }

// DecodeV3 decodes a canonical Fari 2 block written by EncodeV3 (0..MaxBlockV1
// rows with a big-endian uint32 count and V2 zigzag time escape).
func DecodeV3(buf []byte) ([]Event, error) { return decode(buf, true, true) }

func decode(buf []byte, v2, wide bool) ([]Event, error) {
	var n, countSize int
	if wide {
		if len(buf) < 4 {
			return nil, errBlock
		}
		raw := binary.BigEndian.Uint32(buf)
		if raw > uint32(MaxBlockV1) {
			return nil, errSizeV1
		}
		n = int(raw)
		if n == 0 {
			if len(buf) != 4 {
				return nil, errBlock
			}
			return []Event{}, nil
		}
		countSize = 4
	} else {
		if len(buf) < 34 {
			return nil, errBlock
		}
		n = int(binary.BigEndian.Uint16(buf))
		if n == 0 || n > MaxBlock {
			return nil, errSize
		}
		countSize = 2
	}
	hdr := countSize + 32
	if len(buf) < hdr {
		return nil, errBlock
	}
	// Beyond the first two rows, even an unchanged sample needs four bits.
	if n >= 2 && (len(buf)-hdr)*8 < 66+(n-2)*4 {
		return nil, errBlock
	}
	prev := Event{binary.BigEndian.Uint64(buf[countSize:]), binary.BigEndian.Uint64(buf[countSize+8:]), binary.BigEndian.Uint64(buf[countSize+16:]), math.Float64frombits(binary.BigEndian.Uint64(buf[countSize+24:]))}
	if !prev.valid() {
		return nil, errEvent
	}
	events := make([]Event, n)
	events[0] = prev
	r := bitReader{src: buf[hdr:]}
	var obs, decision, confidence window
	var delta int64
	for i := 1; i < n; i++ {
		if i == 1 {
			delta = int64(r.take(63))
		} else {
			delta += r.clock(v2)
		}
		// A positive signed overflow also maps to a negative delta.
		if delta < 0 || uint64(delta) > math.MaxInt64-prev.Time {
			return nil, errEvent
		}
		e := Event{
			Time:        prev.Time + uint64(delta),
			Observation: prev.Observation ^ r.xor(&obs),
			Decision:    prev.Decision ^ r.xor(&decision),
			Confidence:  math.Float64frombits(math.Float64bits(prev.Confidence) ^ r.xor(&confidence)),
		}
		if r.bad {
			return nil, errBlock
		}
		if !e.valid() {
			return nil, errEvent
		}
		events[i] = e
		prev = e
	}
	if len(r.src) > 0 || r.left >= 8 || r.word != 0 {
		return nil, errBlock
	}
	return events, nil
}
