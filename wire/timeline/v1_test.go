package timeline

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func makeSteadyEvents(n int, startTime uint64) []Event {
	rows := make([]Event, n)
	for i := range rows {
		rows[i] = Event{
			Time:        startTime + uint64(i)*125000000,
			Observation: uint64(i % 1021),
			Decision:    uint64(i % 17),
			Confidence:  0.5,
		}
	}
	return rows
}

func makeIncompressibleEvents(n int, startTime uint64, seed uint64) []Event {
	rng := rand.New(rand.NewPCG(seed, seed^0x517cc1b7))
	rows := make([]Event, n)
	t := startTime
	var obs, dec, conf uint64
	// Alternate XOR window widths by >12 bits (64/51 and 62/49) so every row
	// reopens all three Gorilla XOR windows (~33.6 B/row > 32 B raw), while
	// advancing t by at most (n/2)*2^45 <= 2^60 << math.MaxInt64.
	for i := range rows {
		if i%2 == 0 {
			t += 1 << 45
			obs ^= rng.Uint64() | (1 << 63) | 1
			dec ^= rng.Uint64() | (1 << 63) | 1
			conf ^= (0x2aa << 52) | (rng.Uint64() & ((1 << 52) - 1)) | 1
		} else {
			obs ^= (rng.Uint64() & ((1 << 51) - 1)) | (1 << 50) | 1
			dec ^= (rng.Uint64() & ((1 << 51) - 1)) | (1 << 50) | 1
			conf ^= (rng.Uint64() & ((1 << 49) - 1)) | (1 << 48) | 1
		}
		rows[i] = Event{
			Time:        t,
			Observation: obs,
			Decision:    dec,
			Confidence:  math.Float64frombits(conf),
		}
	}
	if n > 0 {
		rows[0].Confidence = math.Copysign(0, -1)
	}
	return rows
}

func makeConstantEvents(n int, startTime uint64) []Event {
	rows := make([]Event, n)
	for i := range rows {
		rows[i].Time = startTime + uint64(i)*125000000
	}
	return rows
}

func writeSignedFrame(t *testing.T, s Store, version string, payload []byte, declaredSize *uint32) {
	t.Helper()
	path, err := s.path()
	if err != nil {
		t.Fatal(err)
	}
	sz := uint32(len(payload))
	if declaredSize != nil {
		sz = *declaredSize
	}
	data := make([]byte, headerSize)
	copy(data, version)
	binary.BigEndian.PutUint32(data[4:], sz)
	owner := s.identity()
	copy(data[8:40], owner[:])
	data = append(data, payload...)
	sum := sha256.Sum256(data)
	if err := os.WriteFile(path, append(data, sum[:]...), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLimitsConstants(t *testing.T) {
	if MaxBlock != limits.V0.MemoryPageRows || MaxBlock != 4096 {
		t.Fatalf("MaxBlock = %d, want %d (4096)", MaxBlock, limits.V0.MemoryPageRows)
	}
	if MaxBlockV1 != limits.V1.MemoryPageRows || MaxBlockV1 != 65536 {
		t.Fatalf("MaxBlockV1 = %d, want %d (65536)", MaxBlockV1, limits.V1.MemoryPageRows)
	}
}

func TestV0BitCompatibilityAndBoundaries(t *testing.T) {
	events := []Event{
		{0, 123, 456, .5},
		{0, 56, 999, math.Copysign(0, -1)},
		{234561, 2871, 666, .001},
		{469121, 2281, 996, .002},
	}
	const vector1 = "00040000000000000000000000000000007b00000000000001c83fe00000000000000000000000000001f2343f6262fc02afff800000000001ca20fa1761f2fb81edfa83126e978d4ff7f8f7a5fb281c"
	const vector2 = "00040000000000000000000000000000007b00000000000001c83fe00000000000000000000000000001f2343f6262fc02afffa5ca20bd0bb0f97dc0f6fd4189374bc6a7fbfc7bd2fd940e"

	b1, err := Encode(events)
	if err != nil || hex.EncodeToString(b1) != vector1 {
		t.Fatalf("Encode v1 vector mismatch: err=%v hex=%x", err, b1)
	}
	b2, err := EncodeV2(events)
	if err != nil || hex.EncodeToString(b2) != vector2 {
		t.Fatalf("EncodeV2 v2 vector mismatch: err=%v hex=%x", err, b2)
	}
	// EncodeV3 widens only the leading row count from uint16 to uint32.
	b3, err := EncodeV3(events)
	if err != nil || hex.EncodeToString(b3) != "00000004"+vector2[4:] {
		t.Fatalf("EncodeV3 vector mismatch: err=%v hex=%x", err, b3)
	}

	rows4097 := makeConstantEvents(4097, 0)
	if _, err := Encode(rows4097[:4096]); err != nil {
		t.Fatalf("Encode(4096): %v", err)
	}
	if _, err := EncodeV2(rows4097[:4096]); err != nil {
		t.Fatalf("EncodeV2(4096): %v", err)
	}
	for _, bad := range [][]Event{nil, {}, rows4097} {
		if _, err := Encode(bad); err == nil {
			t.Fatalf("Encode accepted len %d", len(bad))
		}
		if _, err := EncodeV2(bad); err == nil {
			t.Fatalf("EncodeV2 accepted len %d", len(bad))
		}
	}
	badV0Hdr := make([]byte, 34)
	for _, count := range []uint16{0, 4097, math.MaxUint16} {
		binary.BigEndian.PutUint16(badV0Hdr, count)
		if _, err := Decode(badV0Hdr); err == nil {
			t.Fatalf("Decode accepted v0 count %d", count)
		}
		if _, err := DecodeV2(badV0Hdr); err == nil {
			t.Fatalf("DecodeV2 accepted v0 count %d", count)
		}
	}
	if _, err := Pack(rows4097[:4096], 4096); err != nil {
		t.Fatalf("Pack(4096, 4096): %v", err)
	}
	if _, err := Pack(rows4097[:1], 4097); err == nil {
		t.Fatal("Pack accepted page 4097")
	}
	if _, err := Pack(nil, 1); err == nil {
		t.Fatal("Pack accepted 0 rows")
	}

	// Store v0 accepts 4,096 and rejects 0 and 4,097.
	s := Store{Dir: t.TempDir(), Seat: "v0"}
	if _, err := s.Append("", nil); err == nil {
		t.Fatal("Append accepted 0 rows")
	}
	if _, err := s.Append("", rows4097); err == nil {
		t.Fatal("Append accepted 4097 rows")
	}
	h, err := s.Append("", rows4097[:4096])
	if err != nil {
		t.Fatalf("Append(4096): %v", err)
	}
	if tag := string(readFile(t, s)[:4]); tag != "FTM2" {
		t.Fatalf("Append(4096) tag = %q, want FTM2", tag)
	}
	if _, err := s.AppendIndexed(h.Digest, nil, 1); err == nil {
		t.Fatal("AppendIndexed accepted 0 rows")
	}
	if _, err := s.AppendIndexed(h.Digest, makeConstantEvents(4097, h.Last+1), 4096); err == nil {
		t.Fatal("AppendIndexed accepted 4097 rows")
	}
	if _, err := s.AppendIndexed(h.Digest, makeConstantEvents(1, h.Last+1), 4097); err == nil {
		t.Fatal("AppendIndexed accepted page 4097")
	}
	if _, err := s.AppendIndexed(h.Digest, makeConstantEvents(4096, h.Last+1), 4096); err != nil {
		t.Fatalf("AppendIndexed(4096, 4096): %v", err)
	}
	if err := s.Stream(h.Digest, 4097, bytes.NewReader(nil), func(Head) error { return nil }); err == nil {
		t.Fatal("Stream accepted batch 4097")
	}
	if err := s.Stream(h.Digest, 0, bytes.NewReader(nil), func(Head) error { return nil }); err == nil {
		t.Fatal("Stream accepted batch 0")
	}
}

func TestCodecV3BoundariesAndRoundTrip(t *testing.T) {
	// 0-row empty block (nil and empty slice).
	for _, empty := range [][]Event{nil, {}} {
		enc, err := EncodeV3(empty)
		if err != nil {
			t.Fatalf("EncodeV3(empty): %v", err)
		}
		if !bytes.Equal(enc, []byte{0, 0, 0, 0}) {
			t.Fatalf("EncodeV3(empty) = %x, want 00000000", enc)
		}
		dec, err := DecodeV3(enc)
		if err != nil || len(dec) != 0 {
			t.Fatalf("DecodeV3(empty) = len %d err=%v", len(dec), err)
		}
	}
	for _, bad := range [][]byte{{}, {0}, {0, 0}, {0, 0, 0}, {0, 0, 0, 0, 0}} {
		if _, err := DecodeV3(bad); err == nil {
			t.Fatalf("DecodeV3 accepted malformed empty %x", bad)
		}
	}

	// Exact uint16 boundary (65,535, 65,536) and smaller sizes.
	for _, n := range []int{1, 2, 4096, 4097, 65535, 65536} {
		steady := makeConstantEvents(n, 100)
		enc, err := EncodeV3(steady)
		if err != nil {
			t.Fatalf("EncodeV3 steady %d: %v", n, err)
		}
		if gotCount := binary.BigEndian.Uint32(enc[:4]); gotCount != uint32(n) {
			t.Fatalf("steady %d: header count = %d", n, gotCount)
		}
		if n >= 2 {
			wantLen := 36 + (66+(n-2)*4+7)/8
			if len(enc) != wantLen {
				t.Fatalf("steady %d: len = %d, want %d", n, len(enc), wantLen)
			}
		}
		dec, err := DecodeV3(enc)
		if err != nil || !bytes.Equal(Raw(dec), Raw(steady)) {
			t.Fatalf("DecodeV3 steady %d failed: err=%v len=%d", n, err, len(dec))
		}
		for _, cut := range []int{0, 3, 4, 35, len(enc) - 1} {
			if _, err := DecodeV3(enc[:cut]); err == nil {
				t.Fatalf("DecodeV3 steady %d accepted cut at %d", n, cut)
			}
		}
		if _, err := DecodeV3(append(bytes.Clone(enc), 0)); err == nil {
			t.Fatalf("DecodeV3 steady %d accepted trailing zero byte", n)
		}

		// Random incompressible events (with -0.0 confidence preservation).
		rnd := makeIncompressibleEvents(n, 0, uint64(n)+7)
		rEnc, err := EncodeV3(rnd)
		if err != nil {
			t.Fatalf("EncodeV3 random %d: %v", n, err)
		}
		if gotCount := binary.BigEndian.Uint32(rEnc[:4]); gotCount != uint32(n) {
			t.Fatalf("random %d: header count = %d", n, gotCount)
		}
		rDec, err := DecodeV3(rEnc)
		if err != nil || !bytes.Equal(Raw(rDec), Raw(rnd)) {
			t.Fatalf("DecodeV3 random %d failed: err=%v", n, err)
		}
	}

	// Non-zero padding bit rejected.
	two, err := EncodeV3([]Event{{}, {}})
	if err != nil {
		t.Fatal(err)
	}
	two[len(two)-1] |= 1
	if _, err := DecodeV3(two); err == nil {
		t.Fatal("DecodeV3 accepted nonzero padding")
	}

	// 65,537 rejected on encode, and oversized uint32 counts rejected on decode.
	if _, err := EncodeV3(make([]Event, 65537)); err == nil {
		t.Fatal("EncodeV3 accepted 65537 rows")
	}
	hdr := make([]byte, 36)
	for _, count := range []uint32{65537, 65538, 1 << 20, math.MaxUint32} {
		binary.BigEndian.PutUint32(hdr, count)
		if _, err := DecodeV3(hdr); err == nil {
			t.Fatalf("DecodeV3 accepted count %d", count)
		}
	}

	// Invalid events rejected.
	for _, bad := range [][]Event{
		{{Time: math.MaxInt64 + 1}},
		{{Time: 5}, {Time: 4}},
		{{Confidence: math.NaN()}},
		{{Confidence: math.Inf(1)}},
		{{Confidence: -0.1}},
		{{}, {Confidence: 1.1}},
	} {
		if _, err := EncodeV3(bad); err == nil {
			t.Fatal("EncodeV3 accepted invalid event")
		}
	}

	// Noncanonical V2 zigzag escape rejected in V3.
	for _, tc := range []struct {
		width uint
		value uint64
	}{
		{1, 0}, {13, 2}, {13, 4093}, {14, 4096},
	} {
		w := bitWriter{dst: make([]byte, 36)}
		binary.BigEndian.PutUint32(w.dst, 3)
		w.put(0, 63)
		w.put(0, 3)
		w.put(15, 4)
		w.put(uint64(tc.width-1), 6)
		w.put(tc.value, tc.width)
		w.put(0, 3)
		if _, err := DecodeV3(w.finish()); err == nil {
			t.Fatalf("DecodeV3 accepted noncanonical width=%d value=%d", tc.width, tc.value)
		}
	}
}

func TestSeekV2BoundariesAndRoundTrip(t *testing.T) {
	// Empty FGI2 index.
	for _, page := range []int{1, 65536} {
		data, err := PackV2(nil, page)
		if err != nil {
			t.Fatalf("PackV2(nil, %d): %v", page, err)
		}
		if len(data) != 20 || string(data[:4]) != "FGI2" {
			t.Fatalf("PackV2(nil, %d): len=%d magic=%q", page, len(data), data[:4])
		}
		idx, err := OpenIndex(data)
		if err != nil || idx.Len() != 0 {
			t.Fatalf("OpenIndex empty: err=%v len=%v", err, idx)
		}
		if got, work, err := idx.Range(0, 0); err != nil || len(got) != 0 || work != 0 {
			t.Fatalf("Range(0,0): %v %d %v", got, work, err)
		}
		if _, _, err := idx.At(0); err == nil {
			t.Fatal("At(0) succeeded on empty FGI2")
		}
		if _, ok, _, err := idx.Latest(42); err != nil || ok {
			t.Fatalf("Latest on empty: %v %v", ok, err)
		}
		if _, ok, _, err := idx.LatestFrom(42, 0); err != nil || ok {
			t.Fatalf("LatestFrom on empty: %v %v", ok, err)
		}
		if _, ok, err := idx.LatestHot(42, nil); err != nil || ok {
			t.Fatalf("LatestHot on empty: %v %v", ok, err)
		}
		if _, err := OpenIndex(data[:19]); err == nil {
			t.Fatal("accepted truncated empty FGI2")
		}
		if _, err := OpenIndex(append(bytes.Clone(data), 0)); err == nil {
			t.Fatal("accepted trailing byte on empty FGI2")
		}
		badPages := bytes.Clone(data)
		binary.LittleEndian.PutUint32(badPages[12:], 1)
		if _, err := OpenIndex(badPages); err == nil {
			t.Fatal("accepted empty FGI2 with pages=1")
		}
	}

	// Single-page 65,535, single-page 65,536, and multi-page 65,536 + 17.
	for _, tc := range []struct {
		n, page int
	}{
		{65535, 65535},
		{65536, 65536},
		{65536 + 17, 65536},
		{65536 + 17, 65535},
	} {
		rows := makeSteadyEvents(tc.n, 10)
		// Place known unique/duplicate observations at start, boundary, and tail
		// without overwriting the duplicate at index 65,535 when n == 65,536.
		rows[0].Observation = 0xaaaa_0001
		rows[65533].Observation = 0xaaaa_0003
		rows[65534].Observation = 0xaaaa_0002
		if tc.n == 65536 {
			rows[65535].Observation = 0xaaaa_0001 // duplicates row 0; Latest must pick 65,535
		} else if tc.n > 65536 {
			rows[65535].Observation = 0xaaaa_0001
			rows[65536].Observation = 0xaaaa_0001 // duplicates rows 0 and 65,535; Latest must pick 65,536
			rows[tc.n-1].Observation = 0xaaaa_0004
		}
		data, err := PackV2(rows, tc.page)
		if err != nil {
			t.Fatalf("PackV2(%d, %d): %v", tc.n, tc.page, err)
		}
		if string(data[:4]) != "FGI2" {
			t.Fatalf("magic = %q", data[:4])
		}
		idx, err := OpenIndex(data)
		if err != nil || idx.Len() != tc.n {
			t.Fatalf("OpenIndex(%d, %d): err=%v", tc.n, tc.page, err)
		}
		for _, pos := range []int{0, 65534, tc.n - 1} {
			got, _, err := idx.At(pos)
			if err != nil || got != rows[pos] {
				t.Fatalf("(%d,%d) At(%d) = %+v %v, want %+v", tc.n, tc.page, pos, got, err, rows[pos])
			}
		}
		if tc.n > 65536 {
			sub, _, err := idx.Range(65534, 65538)
			if err != nil || !bytes.Equal(Raw(sub), Raw(rows[65534:65538])) {
				t.Fatalf("(%d,%d) cross-page Range failed: %v", tc.n, tc.page, err)
			}
			got, ok, _, err := idx.Latest(0xaaaa_0001)
			if err != nil || !ok || got != rows[65536] {
				t.Fatalf("(%d,%d) Latest dup = %+v %v %v", tc.n, tc.page, got, ok, err)
			}
		} else if tc.n == 65536 {
			got, ok, _, err := idx.Latest(0xaaaa_0001)
			if err != nil || !ok || got != rows[65535] {
				t.Fatalf("Latest dup at 65535 = %+v %v %v", got, ok, err)
			}
			// Flip the page's uint32 count from 65536 to 0 (simulating uint16 wrap) and 65535 -> rejected.
			firstPage := int(binary.LittleEndian.Uint32(data[16+8*tc.n:]))
			for _, badCnt := range []uint32{0, 65535, 65537} {
				damaged := bytes.Clone(data)
				binary.BigEndian.PutUint32(damaged[firstPage:], badCnt)
				if _, err := OpenIndex(damaged); err == nil {
					t.Fatalf("OpenIndex accepted FGI2 page with bad count %d", badCnt)
				}
			}
		}
		all, _, err := idx.Range(0, tc.n)
		if err != nil || !bytes.Equal(Raw(all), Raw(rows)) {
			t.Fatalf("(%d,%d) full Range mismatch: %v", tc.n, tc.page, err)
		}
		if got, ok, err := idx.LatestHot(0xaaaa_0003, all); err != nil || !ok || got != rows[65533] {
			t.Fatalf("(%d,%d) LatestHot failed: %v %v %v", tc.n, tc.page, got, ok, err)
		}
	}

	// Boundary rejections and unknown index versions.
	one := []Event{{Time: 1}}
	for _, page := range []int{-1, 0, 65537} {
		if _, err := PackV2(one, page); err == nil {
			t.Fatalf("PackV2 accepted page %d", page)
		}
	}
	goodV0, err := Pack(one, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, magic := range []string{"FGI0", "FGI3", "XXXX", "\x00\x00\x00\x00"} {
		bad := bytes.Clone(goodV0)
		copy(bad[:4], magic)
		if _, err := OpenIndex(bad); err == nil {
			t.Fatalf("OpenIndex accepted unknown magic %q", magic)
		}
	}
	badV0Page := bytes.Clone(goodV0)
	binary.LittleEndian.PutUint32(badV0Page[8:], 4097)
	if _, err := OpenIndex(badV0Page); err == nil {
		t.Fatal("OpenIndex accepted FGI1 with page=4097")
	}
	badV0Empty := make([]byte, 20)
	copy(badV0Empty[:4], "FGI1")
	binary.LittleEndian.PutUint32(badV0Empty[8:], 1)
	binary.LittleEndian.PutUint32(badV0Empty[16:], 20)
	if _, err := OpenIndex(badV0Empty); err == nil {
		t.Fatal("OpenIndex accepted empty FGI1")
	}
	goodV2, err := PackV2(one, 1)
	if err != nil {
		t.Fatal(err)
	}
	badV2Page := bytes.Clone(goodV2)
	binary.LittleEndian.PutUint32(badV2Page[8:], 65537)
	if _, err := OpenIndex(badV2Page); err == nil {
		t.Fatal("OpenIndex accepted FGI2 with page=65537")
	}
}

func TestStoreWindowStreamSyncV1AndMixedChain(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "mem"), Seat: "ada"}
	var all []Event

	// 1. Write v0 prefix: FTM1 + FTM2 + FTG1.
	ftm1Rows := []Event{{Time: 1, Observation: 0xcafe_babe_0001}, {Time: 2, Observation: 0xcafe_babe_0002}}
	ftm1Blob, err := Encode(ftm1Rows)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.open(true)
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.writeFrame(f, Head{}, ftm1Rows, "FTM1", ftm1Blob)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	all = append(all, ftm1Rows...)

	ftm2Rows := makeSteadyEvents(100, h.Last+1)
	h, err = s.Append(h.Digest, ftm2Rows)
	if err != nil {
		t.Fatal(err)
	}
	all = append(all, ftm2Rows...)

	ftg1Rows := makeSteadyEvents(10, h.Last+1)
	h, err = s.AppendIndexed(h.Digest, ftg1Rows, 4)
	if err != nil {
		t.Fatal(err)
	}
	all = append(all, ftg1Rows...)
	v0Prefix := readFile(t, s)

	// 2. Append empty v1 FTM3 and FTG2 blocks; Last and Events stay unchanged.
	prevLast, prevEvents := h.Last, h.Events
	off := h.FileBytes
	h, err = s.AppendV1(h.Digest, nil)
	if err != nil || h.Events != prevEvents || h.Last != prevLast {
		t.Fatalf("AppendV1(nil): h=%+v err=%v", h, err)
	}
	if tag := string(readFile(t, s)[off : off+4]); tag != "FTM3" {
		t.Fatalf("empty AppendV1 tag = %q, want FTM3", tag)
	}
	off = h.FileBytes
	h, err = s.AppendIndexedV1(h.Digest, nil, 65536)
	if err != nil || h.Events != prevEvents || h.Last != prevLast {
		t.Fatalf("AppendIndexedV1(nil): h=%+v err=%v", h, err)
	}
	if tag := string(readFile(t, s)[off : off+4]); tag != "FTG2" {
		t.Fatalf("empty AppendIndexedV1 tag = %q, want FTG2", tag)
	}
	// Backwards timestamp after empty v1 frames must still be rejected.
	if _, err := s.AppendV1(h.Digest, []Event{{Time: prevLast - 1}}); err == nil {
		t.Fatal("AppendV1 allowed clock regression after empty frame")
	}

	// 3. Compressible 65,536-row FTM3 block.
	off = h.FileBytes
	steady65536 := makeConstantEvents(65536, h.Last+1)
	h, err = s.AppendV1(h.Digest, steady65536)
	if err != nil {
		t.Fatalf("AppendV1(65536 steady): %v", err)
	}
	if tag := string(readFile(t, s)[off : off+4]); tag != "FTM3" {
		t.Fatalf("steady 65536 tag = %q, want FTM3", tag)
	}
	all = append(all, steady65536...)

	// 4. Incompressible random 65,536-row block -> FTR2 raw fallback (2 MiB > v0 256 KiB).
	off = h.FileBytes
	rand65536 := makeIncompressibleEvents(65536, h.Last+1, 101)
	h, err = s.AppendV1(h.Digest, rand65536)
	if err != nil {
		t.Fatalf("AppendV1(65536 random): %v", err)
	}
	if tag := string(readFile(t, s)[off : off+4]); tag != "FTR2" {
		t.Fatalf("random 65536 tag = %q, want FTR2", tag)
	}
	all = append(all, rand65536...)

	// 5. Indexed 65,535-row and worst-case incompressible 65,536-row FTG2 blocks (~2.94 MiB).
	idx65535 := makeSteadyEvents(65535, h.Last+1)
	off = h.FileBytes
	h, err = s.AppendIndexedV1(h.Digest, idx65535, 65535)
	if err != nil {
		t.Fatalf("AppendIndexedV1(65535): %v", err)
	}
	if tag := string(readFile(t, s)[off : off+4]); tag != "FTG2" {
		t.Fatalf("indexed 65535 tag = %q, want FTG2", tag)
	}
	all = append(all, idx65535...)

	idx65536 := makeIncompressibleEvents(65536, h.Last+1, 202)
	idx65536[0].Observation = 0xdead_beef_0001
	idx65536[65535].Observation = 0xdead_beef_0002
	off = h.FileBytes
	h, err = s.AppendIndexedV1(h.Digest, idx65536, 65536)
	if err != nil {
		t.Fatalf("AppendIndexedV1(65536 random): %v", err)
	}
	if tag := string(readFile(t, s)[off : off+4]); tag != "FTG2" {
		t.Fatalf("indexed 65536 tag = %q, want FTG2", tag)
	}
	all = append(all, idx65536...)

	// v0 prefix must be untouched byte-for-byte.
	fullFile := readFile(t, s)
	if !bytes.Equal(fullFile[:len(v0Prefix)], v0Prefix) {
		t.Fatal("v0 prefix mutated on v1 append")
	}

	// Full Read verifies chain, digests, and exact decoded bytes across all 7 frame kinds.
	var got []Event
	readHead, err := s.Read(func(batch []Event) error {
		got = append(got, batch...)
		return nil
	})
	if err != nil || readHead != h || !bytes.Equal(Raw(got), Raw(all)) {
		t.Fatalf("Read mixed chain failed: err=%v head=%+v want=%+v len=%d/%d", err, readHead, h, len(got), len(all))
	}

	// Window over the entire mixed chain and over a tail spanning FTG2 frames.
	w, err := s.Window(len(all))
	if err != nil || w.Head != h {
		t.Fatalf("Window(all): %v", err)
	}
	if e, err := w.AtFromEnd(0); err != nil || e != idx65536[65535] {
		t.Fatalf("AtFromEnd(0): %+v %v", e, err)
	}
	if e, err := w.AtFromEnd(65535); err != nil || e != idx65536[0] {
		t.Fatalf("AtFromEnd(65535): %+v %v", e, err)
	}
	if e, ok, err := w.Latest(0xdead_beef_0001); err != nil || !ok || e != idx65536[0] {
		t.Fatalf("Latest(first of 65536 page): %+v %v %v", e, ok, err)
	}
	if e, ok, err := w.Latest(0xcafe_babe_0001); err != nil || !ok || e != ftm1Rows[0] {
		t.Fatalf("Latest(v0 FTM1 row): %+v %v %v", e, ok, err)
	}
	rec, err := w.Recent(4)
	if err != nil || !bytes.Equal(Raw(rec), Raw(idx65536[65532:])) {
		t.Fatalf("Recent(4): %v", err)
	}

	// Window on FTG2-only store decodes 0 rows until queried.
	sFTG := Store{Dir: t.TempDir(), Seat: "lazy"}
	if _, err := sFTG.AppendIndexedV1("", idx65536, 65536); err != nil {
		t.Fatal(err)
	}
	lw, err := sFTG.Window(65536)
	if err != nil || lw.Decoded != 0 {
		t.Fatalf("lazy FTG2 Window: decoded=%d err=%v", lw.Decoded, err)
	}
	if e, err := lw.AtFromEnd(0); err != nil || e != idx65536[65535] || lw.Decoded != 65536 {
		t.Fatalf("lazy FTG2 AtFromEnd(0): decoded=%d err=%v", lw.Decoded, err)
	}

	// Reject 65,537 rows / page on v1 write paths.
	over := makeConstantEvents(65537, h.Last+1)
	if _, err := s.AppendV1(h.Digest, over); err == nil {
		t.Fatal("AppendV1 accepted 65537 rows")
	}
	if _, err := s.AppendIndexedV1(h.Digest, over, 65536); err == nil {
		t.Fatal("AppendIndexedV1 accepted 65537 rows")
	}
	if _, err := s.AppendIndexedV1(h.Digest, over[:1], 65537); err == nil {
		t.Fatal("AppendIndexedV1 accepted page 65537")
	}
	if _, err := s.AppendIndexedV1(h.Digest, over[:1], 0); err == nil {
		t.Fatal("AppendIndexedV1 accepted page 0")
	}
	for _, badBatch := range []int{-1, 0, 65537} {
		if err := s.StreamV1(h.Digest, badBatch, bytes.NewReader(nil), func(Head) error { return nil }); err == nil {
			t.Fatalf("StreamV1 accepted batch %d", badBatch)
		}
	}

	// SyncV1 and StreamV1 at exact 65,536 boundary (with resume).
	sSync := Store{Dir: t.TempDir(), Seat: "syncv1"}
	syncRows := makeConstantEvents(65536+5, 1)
	rawSync := Raw(syncRows)
	if _, err := sSync.SyncV1(bytes.NewReader(rawSync[:65536*32+8])); err == nil {
		t.Fatal("SyncV1 accepted partial trailing row")
	}
	part, err := sSync.Read(nil)
	if err != nil || part.Events != 65536 || part.Blocks != 1 {
		t.Fatalf("SyncV1 partial head: %+v %v", part, err)
	}
	done, err := sSync.SyncV1(bytes.NewReader(rawSync))
	if err != nil || done.Events != 65541 || done.Blocks != 2 {
		t.Fatalf("SyncV1 resume head: %+v %v", done, err)
	}
	if _, err := sSync.SyncV1(bytes.NewReader(rawSync)); err != nil {
		t.Fatalf("SyncV1 idempotent retry: %v", err)
	}

	sStream := Store{Dir: t.TempDir(), Seat: "streamv1"}
	acks := 0
	if err := sStream.StreamV1("", 65536, bytes.NewReader(Raw(steady65536)), func(Head) error { acks++; return nil }); err != nil || acks != 2 {
		t.Fatalf("StreamV1(65536): acks=%d err=%v", acks, err)
	}
	if sh, err := sStream.Read(nil); err != nil || sh.Events != 65536 || sh.Blocks != 1 {
		t.Fatalf("StreamV1 readback: %+v %v", sh, err)
	}
}

func TestStoreRejectsUnknownVersionsAndMismatches(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "bad"}
	one := []Event{{Time: 1}}
	fgi1, err := Pack(one, 1)
	if err != nil {
		t.Fatal(err)
	}
	fgi2, err := PackV2(one, 1)
	if err != nil {
		t.Fatal(err)
	}
	fgi2Empty, err := PackV2(nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(first, last uint64, idx []byte) []byte {
		b := make([]byte, 16, 16+len(idx))
		binary.LittleEndian.PutUint64(b, first)
		binary.LittleEndian.PutUint64(b[8:], last)
		return append(b, idx...)
	}

	// Unknown frame tags.
	ftm3One, _ := EncodeV3(one)
	for _, tag := range []string{"FTM0", "FTM4", "FTR0", "FTR3", "FTG0", "FTG3", "XXXX"} {
		writeSignedFrame(t, s, tag, ftm3One, nil)
		if _, err := s.Read(nil); err == nil {
			t.Fatalf("Store.Read accepted unknown frame version %q", tag)
		}
		if _, err := s.Window(1); err == nil {
			t.Fatalf("Store.Window accepted unknown frame version %q", tag)
		}
	}

	// Cross-version index payloads and non-zero empty FTG2 bounds.
	for _, tc := range []struct {
		name, tag string
		payload   []byte
	}{
		{"FTG1_with_FGI2", "FTG1", wrap(1, 1, fgi2)},
		{"FTG2_with_FGI1", "FTG2", wrap(1, 1, fgi1)},
		{"FTG2_empty_nonzero_first", "FTG2", wrap(1, 0, fgi2Empty)},
		{"FTG2_empty_nonzero_last", "FTG2", wrap(0, 1, fgi2Empty)},
		{"FTR1_4097_rows", "FTR1", Raw(make([]Event, 4097))},
		{"FTR2_65537_rows", "FTR2", Raw(make([]Event, 65537))},
		{"FTR2_empty", "FTR2", nil},
		{"FTM3_too_short", "FTM3", []byte{0, 0, 0}},
		{"FTM3_empty_trailing", "FTM3", []byte{0, 0, 0, 0, 0}},
		{"FTG2_too_short", "FTG2", make([]byte, 35)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeSignedFrame(t, s, tc.tag, tc.payload, nil)
			if _, err := s.Read(nil); err == nil {
				t.Fatalf("Store.Read accepted %s", tc.name)
			}
		})
	}

	// FTM3 header claiming 65,537 rows.
	badFTM3 := make([]byte, 36)
	binary.BigEndian.PutUint32(badFTM3, 65537)
	writeSignedFrame(t, s, "FTM3", badFTM3, nil)
	if _, err := s.Read(nil); err == nil {
		t.Fatal("Store.Read accepted FTM3 with count 65537")
	}

	// Declared size exceeding v0 maxFrame (256 KiB) or v1 maxFrameV1 (4 MiB).
	overV0 := uint32(maxFrame + 1)
	writeSignedFrame(t, s, "FTM2", nil, &overV0)
	if _, err := s.Read(nil); err == nil {
		t.Fatal("Store.Read accepted FTM2 declared size > maxFrame")
	}
	overV1 := uint32(maxFrameV1 + 1)
	writeSignedFrame(t, s, "FTM3", nil, &overV1)
	if _, err := s.Read(nil); err == nil {
		t.Fatal("Store.Read accepted FTM3 declared size > maxFrameV1")
	}
}

func FuzzCanonicalTimelineV3(f *testing.F) {
	for _, events := range [][]Event{
		nil,
		{{}},
		{{}, {Time: 1}},
		{{}, {Time: 3, Decision: 1}, {Time: 999999, Decision: 2, Confidence: 1}},
	} {
		buf, _ := EncodeV3(events)
		f.Add(buf)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		rows, err := DecodeV3(b)
		if err != nil {
			return
		}
		again, err := EncodeV3(rows)
		if err != nil || !bytes.Equal(b, again) {
			t.Fatal("accepted noncanonical v3 block")
		}
	})
}
