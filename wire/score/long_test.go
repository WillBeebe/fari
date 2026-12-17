package score

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"runtime"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
)

// seekBuffer is an in-memory io.ReadWriteSeeker for exact short-stream tests.
type seekBuffer struct {
	buf []byte
	pos int64
}

func (b *seekBuffer) Write(p []byte) (int, error) {
	end := b.pos + int64(len(p))
	if end > int64(len(b.buf)) {
		grow := make([]byte, end-int64(len(b.buf)))
		b.buf = append(b.buf, grow...)
	}
	copy(b.buf[b.pos:end], p)
	b.pos = end
	return len(p), nil
}

func (b *seekBuffer) Read(p []byte) (int, error) {
	if b.pos >= int64(len(b.buf)) {
		return 0, io.EOF
	}
	n := copy(p, b.buf[b.pos:])
	b.pos += int64(n)
	return n, nil
}

func (b *seekBuffer) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = b.pos + offset
	case io.SeekEnd:
		next = int64(len(b.buf)) + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if next < 0 {
		return 0, errors.New("negative seek")
	}
	b.pos = next
	return next, nil
}

// headCaptureWriteSeeker captures the leading window (for RIFF/RF64 header
// inspection) and tracks logical size without retaining gigabytes of PCM.
type headCaptureWriteSeeker struct {
	head     [256]byte
	pos      int64
	size     int64
	readable bool
}

func (h *headCaptureWriteSeeker) Write(p []byte) (int, error) {
	if h.pos < int64(len(h.head)) {
		n := copy(h.head[h.pos:], p)
		_ = n
	}
	h.pos += int64(len(p))
	if h.pos > h.size {
		h.size = h.pos
	}
	return len(p), nil
}

func (h *headCaptureWriteSeeker) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = h.pos + offset
	case io.SeekEnd:
		next = h.size + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if next < 0 {
		return 0, errors.New("negative seek")
	}
	h.pos = next
	return next, nil
}

type sparseReadWriteSeeker struct {
	headCaptureWriteSeeker
}

func (s *sparseReadWriteSeeker) Read(p []byte) (int, error) {
	if s.pos >= s.size {
		return 0, io.EOF
	}
	avail := int(min(int64(len(p)), s.size-s.pos))
	clear(p[:avail])
	if s.pos < int64(len(s.head)) {
		copy(p[:avail], s.head[s.pos:])
	}
	s.pos += int64(avail)
	return avail, nil
}

type sparseWriteSeekerReaderAt struct {
	headCaptureWriteSeeker
}

func (s *sparseWriteSeekerReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative ReadAt offset")
	}
	if off >= s.size {
		return 0, io.EOF
	}
	avail := int(min(int64(len(p)), s.size-off))
	clear(p[:avail])
	if off < int64(len(s.head)) {
		copy(p[:avail], s.head[off:])
	}
	if avail < len(p) {
		return avail, io.EOF
	}
	return avail, nil
}

func verifyRF64Header(t *testing.T, h []byte, wantDataBytes uint64) {
	t.Helper()
	if len(h) < rf64HeaderBytes {
		t.Fatalf("short RF64 header: %d bytes", len(h))
	}
	le := binary.LittleEndian
	if string(h[0:4]) != "RF64" || le.Uint32(h[4:8]) != math.MaxUint32 || string(h[8:12]) != "WAVE" {
		t.Fatalf("bad RF64 container: %q size=%#x %q", h[0:4], le.Uint32(h[4:8]), h[8:12])
	}
	if string(h[12:16]) != "ds64" || le.Uint32(h[16:20]) != rf64DS64BodySize {
		t.Fatalf("bad ds64 chunk: %q len=%d", h[12:16], le.Uint32(h[16:20]))
	}
	if got := le.Uint64(h[20:28]); got != wantDataBytes+72 {
		t.Fatalf("ds64 riffSize = %d, want %d", got, wantDataBytes+72)
	}
	if got := le.Uint64(h[28:36]); got != wantDataBytes {
		t.Fatalf("ds64 dataSize = %d, want %d", got, wantDataBytes)
	}
	if got := le.Uint64(h[36:44]); got != wantDataBytes/stride {
		t.Fatalf("ds64 sampleCount = %d, want %d", got, wantDataBytes/stride)
	}
	if got := le.Uint32(h[44:48]); got != 0 {
		t.Fatalf("ds64 tableLength = %d, want 0", got)
	}
	if string(h[48:52]) != "fmt " || le.Uint32(h[52:56]) != 16 ||
		le.Uint16(h[56:58]) != 1 || le.Uint16(h[58:60]) != channels ||
		le.Uint32(h[60:64]) != rate || le.Uint32(h[64:68]) != rate*stride ||
		le.Uint16(h[68:70]) != stride || le.Uint16(h[70:72]) != 16 {
		t.Fatalf("bad RF64 fmt chunk")
	}
	if string(h[72:76]) != "data" || le.Uint32(h[76:80]) != math.MaxUint32 {
		t.Fatalf("bad RF64 data chunk: %q size=%#x", h[72:76], le.Uint32(h[76:80]))
	}
}

func TestTapeV0PulseLimitNoUnderflow(t *testing.T) {
	for _, mk := range []struct {
		name string
		fn   func() *Tape
	}{
		{"zero_value", func() *Tape { return new(Tape) }},
		{"limits_v0", func() *Tape { return NewTape(limits.V0) }},
	} {
		t.Run(mk.name, func(t *testing.T) {
			// Reach t.pulses == 8190 (maxPulses - 2): rendered beats == 8192 == maxPulses.
			tape := mk.fn()
			if err := tape.Append(Phrase{From: "a", Kind: "end", Tokens: make([]uint16, 8187)}); err != nil {
				t.Fatalf("first phrase (8187): %v", err)
			}
			if tape.pulses != 8188 {
				t.Fatalf("pulses after 8187 tokens = %d, want 8188", tape.pulses)
			}
			// Adding 2 tokens here would need n=2 > 8192-8188-3=1 -> must reject cleanly.
			if err := tape.Append(Phrase{From: "b", Kind: "end", Tokens: []uint16{1, 2}}); err == nil {
				t.Fatal("accepted phrase pushing v0 Tape past maxPulses=8192")
			}
			// Adding 1 token reaches exact maxPulses boundary (t.pulses=8190, beats=8192).
			if err := tape.Append(Phrase{From: "b", Kind: "end", Tokens: []uint16{1}}); err != nil {
				t.Fatalf("exact boundary phrase rejected: %v", err)
			}
			if tape.pulses != 8190 {
				t.Fatalf("pulses at exact cap = %d, want 8190", tape.pulses)
			}
			// Any further phrase when t.pulses == 8190 (8192-8190-3 would underflow in uint64) must fail cleanly.
			for _, extra := range []Phrase{
				{From: "a", Kind: "end", Tokens: []uint16{1}},
				{From: "b", Kind: "which", Tokens: nil},
			} {
				if err := tape.Append(extra); err == nil {
					t.Fatalf("underflow bypass: accepted extra phrase %+v at pulses=%d", extra, tape.pulses)
				}
			}
			if tape.pulses != 8190 || tape.seen != 2 || len(tape.phrases) != 2 {
				t.Fatalf("rejected append mutated tape at cap: pulses=%d seen=%d phrases=%d", tape.pulses, tape.seen, len(tape.phrases))
			}

			// Also test exact t.pulses == 8189 boundary (8192-8189-3 == 0).
			tape2 := mk.fn()
			if err := tape2.Append(Phrase{From: "a", Kind: "end", Tokens: make([]uint16, 2)}); err != nil {
				t.Fatal(err)
			}
			if err := tape2.Append(Phrase{From: "b", Kind: "end", Tokens: make([]uint16, 8185)}); err != nil {
				t.Fatal(err)
			}
			if tape2.pulses != 8189 {
				t.Fatalf("pulses = %d, want 8189", tape2.pulses)
			}
			if err := tape2.Append(Phrase{From: "a", Kind: "end", Tokens: []uint16{1}}); err == nil {
				t.Fatal("accepted 1-token phrase at pulses=8189 exceeding maxPulses=8192")
			}
			if tape2.pulses != 8189 || tape2.seen != 2 || len(tape2.phrases) != 2 {
				t.Fatalf("rejected append mutated tape2: pulses=%d seen=%d phrases=%d", tape2.pulses, tape2.seen, len(tape2.phrases))
			}
		})
	}
}

func TestPhraseLength32Bit(t *testing.T) {
	tokens := make([]uint16, limits.V1.StreamSymbols) // 65536 wraps uint16 to 0
	tokens[0] = 5
	tokens[len(tokens)-1] = 12

	tape := NewTape(limits.V1)
	if err := tape.Append(Phrase{From: "a", Kind: "end", Tokens: tokens}); err != nil {
		t.Fatal(err)
	}
	if len(tape.phrases) != 1 || tape.phrases[0].count != uint32(limits.V1.StreamSymbols) {
		t.Fatalf("span count = %v, want %d", tape.phrases, limits.V1.StreamSymbols)
	}
	wantPulses := uint64(limits.V1.StreamSymbols + 1)
	if tape.pulses != wantPulses {
		t.Fatalf("pulses = %d, want %d", tape.pulses, wantPulses)
	}

	var w headCaptureWriteSeeker
	if err := tape.Render(&w); err != nil {
		t.Fatal(err)
	}
	wantData := (wantPulses + ring - 2) * pulse * stride
	if uint64(w.size) != riffHeaderBytes+wantData {
		t.Fatalf("rendered size = %d, want %d", w.size, riffHeaderBytes+wantData)
	}
	if string(w.head[0:4]) != "RIFF" || binary.LittleEndian.Uint32(w.head[40:44]) != uint32(wantData) {
		t.Fatalf("unexpected short header on 65536-symbol phrase")
	}
	// Verify leading note actually rendered non-zero PCM rather than wrapping count to 0.
	nonZero := false
	for _, b := range w.head[riffHeaderBytes:] {
		if b != 0 {
			nonZero = true
			break
		}
	}
	if !nonZero {
		t.Fatal("65536-symbol phrase rendered silence; length wrapped")
	}

	// Non-power-of-two phrase strictly past 65,536 (70,000 symbols).
	tape2 := NewTape(limits.V1)
	const len70k = 70000
	if err := tape2.Append(Phrase{From: "b", Kind: "end", Tokens: make([]uint16, len70k)}); err != nil {
		t.Fatal(err)
	}
	if len(tape2.phrases) != 1 || tape2.phrases[0].count != len70k || tape2.pulses != len70k+1 {
		t.Fatalf("70000-symbol phrase recorded wrong span/pulses: phrases=%v pulses=%d", tape2.phrases, tape2.pulses)
	}
	var w2 headCaptureWriteSeeker
	if err := tape2.Render(&w2); err != nil {
		t.Fatal(err)
	}
	if wantTotal := uint64(riffHeaderBytes) + (uint64(len70k+1)+ring-2)*pulse*stride; uint64(w2.size) != wantTotal {
		t.Fatalf("70000-symbol rendered size = %d, want %d", w2.size, wantTotal)
	}
}

func TestRF64HeaderBoundaryAndPaths(t *testing.T) {
	// Boundary around 4 GiB - 36 (4,294,967,259 bytes).
	var shortBuf, longBuf bytes.Buffer
	if err := header64(&shortBuf, maxRIFFDataBytes); err != nil {
		t.Fatal(err)
	}
	if shortBuf.Len() != riffHeaderBytes || string(shortBuf.Bytes()[:4]) != "RIFF" ||
		binary.LittleEndian.Uint32(shortBuf.Bytes()[4:8]) != math.MaxUint32 {
		t.Fatalf("bad max-RIFF header: len=%d", shortBuf.Len())
	}
	overBytes := maxRIFFDataBytes + 4
	if err := header64(&longBuf, overBytes); err != nil {
		t.Fatal(err)
	}
	verifyRF64Header(t, longBuf.Bytes(), overBytes)

	// Render >4 GiB via NewTape(limits.V1) using repeated zero symbols (111,850 pulses -> 4,295,040,000 bytes).
	tape := NewTape(limits.V1)
	chunk := make([]uint16, 22369) // +1 breath = 22370 pulses per phrase; 5 phrases = 111850 pulses
	for range 5 {
		if err := tape.Append(Phrase{From: "a", Kind: "end", Tokens: chunk}); err != nil {
			t.Fatal(err)
		}
	}
	wantData := (tape.pulses + ring - 2) * pulse * stride
	if wantData <= maxRIFFDataBytes {
		t.Fatalf("test setup did not exceed 4 GiB RIFF limit: %d", wantData)
	}

	var tapeOut headCaptureWriteSeeker
	if err := tape.Render(&tapeOut); err != nil {
		t.Fatal(err)
	}
	if uint64(tapeOut.size) != rf64HeaderBytes+wantData {
		t.Fatalf("Tape RF64 total bytes = %d, want %d", tapeOut.size, rf64HeaderBytes+wantData)
	}
	verifyRF64Header(t, tapeOut.head[:], wantData)

	// Forward-only NewRF64Stream exceeding 4 GiB without needing reads/shifting.
	var rf64Out headCaptureWriteSeeker
	s, err := NewRF64Stream(&rf64Out)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := s.Append(Phrase{From: "b", Kind: "end", Tokens: chunk}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if uint64(rf64Out.size) != rf64HeaderBytes+wantData {
		t.Fatalf("NewRF64Stream total bytes = %d, want %d", rf64Out.size, rf64HeaderBytes+wantData)
	}
	verifyRF64Header(t, rf64Out.head[:], wantData)

	// ReadWriteSeeker upgrade path via plain NewStream crossing 4 GiB.
	var upgradeOut sparseReadWriteSeeker
	su, err := NewStream(&upgradeOut)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := su.Append(Phrase{From: "a", Kind: "end", Tokens: chunk}); err != nil {
			t.Fatal(err)
		}
	}
	if err := su.Close(); err != nil {
		t.Fatal(err)
	}
	if uint64(upgradeOut.size) != rf64HeaderBytes+wantData {
		t.Fatalf("upgraded NewStream total bytes = %d, want %d", upgradeOut.size, rf64HeaderBytes+wantData)
	}
	verifyRF64Header(t, upgradeOut.head[:], wantData)

	// WriteSeeker + ReaderAt (without io.Reader) upgrade path via plain NewStream crossing 4 GiB.
	var readerAtOut sparseWriteSeekerReaderAt
	sr, err := NewStream(&readerAtOut)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := sr.Append(Phrase{From: "b", Kind: "end", Tokens: chunk}); err != nil {
			t.Fatal(err)
		}
	}
	if err := sr.Close(); err != nil {
		t.Fatal(err)
	}
	if uint64(readerAtOut.size) != rf64HeaderBytes+wantData {
		t.Fatalf("ReaderAt-upgraded NewStream total bytes = %d, want %d", readerAtOut.size, rf64HeaderBytes+wantData)
	}
	verifyRF64Header(t, readerAtOut.head[:], wantData)
}

func TestStreamRejectsOverflowWhenUnreadable(t *testing.T) {
	var wo headCaptureWriteSeeker // implements io.WriteSeeker without io.Reader
	s, err := NewStream(&wo)
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]uint16, 22370)
	for range 5 {
		if err := s.Append(Phrase{From: "a", Kind: "end", Tokens: chunk}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err == nil {
		t.Fatal("expected clear error when >4 GiB NewStream cannot shift unreadable WriteSeeker")
	}
}

func TestStreamByteIdenticalShort(t *testing.T) {
	cases := [][]Phrase{
		nil,
		{{"b", "which", nil}},
		{{"a", "say", []uint16{0}}},
		{{"a", "say", []uint16{0, 0, 1, 0, 0, 0, 0}}, {"b", "echo", []uint16{0, 0}}},
		{
			{"b", "part", []uint16{7}},
			{"b", "cancel", nil},
			{"a", "part", []uint16{1, 8}},
			{"a", "end", []uint16{1, 8, 15}},
			{"b", "echo", []uint16{1, 8, 15}},
		},
	}
	for idx, phrases := range cases {
		var want bytes.Buffer
		if err := Render(&want, phrases); err != nil {
			t.Fatalf("case %d Render: %v", idx, err)
		}
		var got seekBuffer
		s, err := NewStream(&got)
		if err != nil {
			t.Fatalf("case %d NewStream: %v", idx, err)
		}
		for _, p := range phrases {
			if err := s.Append(p); err != nil {
				t.Fatalf("case %d Append: %v", idx, err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatalf("case %d Close: %v", idx, err)
		}
		if !bytes.Equal(got.buf, want.Bytes()) {
			t.Fatalf("case %d stream output differs from Render (got %d bytes, want %d bytes)", idx, len(got.buf), want.Len())
		}
		// Idempotent Close preserves cursor and state.
		if err := s.Close(); err != nil {
			t.Fatalf("case %d second Close: %v", idx, err)
		}
	}
}

func TestStreamBoundedMemory(t *testing.T) {
	runStream := func(phrases int) uint64 {
		var out headCaptureWriteSeeker
		s, err := NewStream(&out)
		if err != nil {
			t.Fatal(err)
		}
		voiced := Phrase{From: "a", Kind: "end", Tokens: []uint16{1, 3, 5, 7}}
		zero := Phrase{From: "b", Kind: "say", Tokens: []uint16{0}}
		for i := range phrases {
			p := zero
			if i%50 == 0 {
				p = voiced
			}
			if err := s.Append(p); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return ms.HeapAlloc
	}
	_ = runStream(100) // warm note tables
	small := runStream(200)
	large := runStream(50000)
	// 250x more phrases must stay flat in live heap.
	if large > small+1<<20 {
		t.Fatalf("stream heap grew unexpectedly: small=%d large=%d", small, large)
	}

	// Each steady-state Append allocates zero bytes once note tables are warm.
	var out headCaptureWriteSeeker
	s, err := NewStream(&out)
	if err != nil {
		t.Fatal(err)
	}
	p := Phrase{From: "a", Kind: "say", Tokens: []uint16{1, 2}}
	if err := s.Append(p); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(20, func() {
		if err := s.Append(p); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("steady-state Stream.Append allocated %v times/phrase, want 0", allocs)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamValidationAndErrors(t *testing.T) {
	if _, err := NewStream(nil); err == nil {
		t.Fatal("accepted nil WriteSeeker")
	}
	var sb seekBuffer
	s, err := NewStream(&sb)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(Phrase{"c", "say", []uint16{1}}); err == nil || sb.pos != riffHeaderBytes {
		t.Fatalf("invalid voice wrote %d bytes (err=%v)", sb.pos-riffHeaderBytes, err)
	}
	if err := s.Append(Phrase{"a", "say", []uint16{16}}); err == nil || sb.pos != riffHeaderBytes {
		t.Fatalf("invalid symbol wrote %d bytes (err=%v)", sb.pos-riffHeaderBytes, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(Phrase{"a", "say", []uint16{1}}); err == nil {
		t.Fatal("accepted Append after Close")
	}

	// Stream rejects appends that would overflow int64 seek offsets cleanly.
	var overflowBuf headCaptureWriteSeeker
	so, err := NewRF64Stream(&overflowBuf)
	if err != nil {
		t.Fatal(err)
	}
	const beatBytes = uint64(pulse * stride)
	so.pulses = (uint64(math.MaxInt64) - rf64HeaderBytes) / beatBytes
	if err := so.Append(Phrase{"a", "say", []uint16{1}}); err == nil {
		t.Fatal("accepted Stream.Append past int64 seek offset bound")
	}
}
