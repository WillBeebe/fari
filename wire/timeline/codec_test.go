package timeline

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math"
	"math/rand/v2"
	"testing"
)

func roundTrip(t *testing.T, events []Event) []byte {
	t.Helper()
	buf, err := Encode(events)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(buf)
	if err != nil {
		t.Fatal(err)
	}
	raw := Raw(events)
	if !bytes.Equal(Raw(got), raw) {
		t.Fatal("event bits changed")
	}
	parsed, err := ParseRaw(raw)
	if err != nil || !bytes.Equal(Raw(parsed), raw) {
		t.Fatal("raw round trip", err)
	}
	v2, err := EncodeV2(events)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeV2(v2)
	if err != nil || !bytes.Equal(Raw(decoded), raw) {
		t.Fatal("v2 round trip", err)
	}
	return buf
}

func TestCodecVector(t *testing.T) {
	// Shared with the independent Rust encoder. The first interval is zero,
	// the next is wide and the last is one ns shorter. Preserve negative zero.
	events := []Event{{0, 123, 456, .5}, {0, 56, 999, math.Copysign(0, -1)}, {234561, 2871, 666, .001}, {469121, 2281, 996, .002}}
	const vector = "00040000000000000000000000000000007b00000000000001c83fe00000000000000000000000000001f2343f6262fc02afff800000000001ca20fa1761f2fb81edfa83126e978d4ff7f8f7a5fb281c"
	const vector2 = "00040000000000000000000000000000007b00000000000001c83fe00000000000000000000000000001f2343f6262fc02afffa5ca20bd0bb0f97dc0f6fd4189374bc6a7fbfc7bd2fd940e"
	v2, err := EncodeV2(events)
	if err != nil || hex.EncodeToString(v2) != vector2 {
		t.Fatalf("unexpected v2 vector %x", v2)
	}
	for i := range len(v2) {
		if _, err := DecodeV2(v2[:i]); err == nil {
			t.Fatalf("accepted v2 cut at byte %d", i)
		}
	}
	buf := roundTrip(t, events)
	if hex.EncodeToString(buf) != vector {
		t.Fatalf("unexpected vector %x", buf)
	}
	for n := range len(buf) {
		if _, err := Decode(buf[:n]); err == nil {
			t.Fatalf("accepted cut at byte %d", n)
		}
	}
	if _, err := Decode(append(buf, 0)); err == nil {
		t.Fatal("accepted trailing zero byte")
	}
}

func TestTimelineDeltaBounds(t *testing.T) {
	for _, d := range []int64{-2049, -2048, -257, -256, -65, -64, -1, 0, 1, 63, 64, 255, 256, 2047, 2048} {
		roundTrip(t, []Event{{}, {Time: 4096}, {Time: uint64(8192 + d)}})
	}
	roundTrip(t, []Event{{}, {}, {Time: math.MaxInt64}, {Time: math.MaxInt64}})
	roundTrip(t, []Event{{Time: math.MaxInt64, Confidence: math.SmallestNonzeroFloat64}})
}

func TestCodecBlocks(t *testing.T) {
	rng := rand.New(rand.NewPCG(400, 1))
	for _, n := range []int{1, 2, 3, 4, 5, 7, 9, 14, 15, 16, 17, 31, 32, 33, 64, 255, 511, 1024, MaxBlock} {
		rows := make([]Event, n)
		var time uint64
		for i := range rows {
			time += uint64(rng.IntN(256))
			rows[i] = Event{time, rng.Uint64(), uint64(rng.IntN(8)), rng.Float64()}
		}
		roundTrip(t, rows)
	}
	same := make([]Event, MaxBlock)
	for i := range same {
		same[i].Time = uint64(i) * 125000000
	}
	if got, want := len(roundTrip(t, same)), 34+(66+(MaxBlock-2)*4+7)/8; got != want {
		t.Fatalf("constant stream took %d bytes, want %d", got, want)
	}
}

func TestCodecInvalid(t *testing.T) {
	for _, bad := range [][]Event{nil, make([]Event, MaxBlock+1), {{Time: math.MaxInt64 + 1}}, {{Time: 5}, {Time: 4}}, {{Confidence: math.NaN()}}, {{Confidence: math.Inf(1)}}, {{Confidence: -.1}}, {{}, {Confidence: 1.1}}} {
		if _, err := Encode(bad); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	for _, bad := range [][]byte{nil, make([]byte, 1), make([]byte, 31), make([]byte, 33), Raw([]Event{{Confidence: math.NaN()}})} {
		if _, err := ParseRaw(bad); err == nil {
			t.Fatal("accepted malformed raw stream")
		}
	}
	badCount := make([]byte, 34)
	for _, count := range []int{0, MaxBlock + 1, 65535} {
		binary.BigEndian.PutUint16(badCount, uint16(count))
		if _, err := Decode(badCount); err == nil {
			t.Fatalf("accepted count %d", count)
		}
	}
	buf := roundTrip(t, []Event{{}, {}})
	buf[len(buf)-1] |= 1
	if _, err := Decode(buf); err == nil {
		t.Fatal("nonzero padding")
	}
}

func TestMalformedTimelineBits(t *testing.T) {
	type field struct {
		value uint64
		bits  uint
	}
	tests := []struct {
		name   string
		count  uint16
		fields []field
	}{
		{"reuse without window", 2, []field{{0, 63}, {2, 2}, {0, 2}}},
		{"new window overruns word", 2, []field{{0, 63}, {3, 2}, {63, 6}, {1, 6}, {3, 2}, {0, 2}}},
		{"missing low edge", 2, []field{{0, 63}, {3, 2}, {0, 6}, {1, 6}, {2, 2}, {0, 2}}},
		{"oversized delta category", 3, []field{{0, 63}, {0, 3}, {6, 3}, {1, 9}, {0, 3}}},
		{"negative delta", 3, []field{{0, 63}, {0, 3}, {2, 2}, {127, 7}, {0, 3}}},
		{"time overflow", 3, []field{{math.MaxInt64, 63}, {0, 3}, {0, 4}}},
		{"delta overflow", 3, []field{{math.MaxInt64, 63}, {0, 3}, {2, 2}, {1, 7}, {0, 3}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := bitWriter{dst: make([]byte, 34)}
			binary.BigEndian.PutUint16(w.dst, tc.count)
			for _, x := range tc.fields {
				w.put(x.value, x.bits)
			}
			if _, err := Decode(w.finish()); err == nil {
				t.Fatal("accepted malformed encoding")
			}
		})
	}
}

func FuzzCanonicalTimeline(f *testing.F) {
	for _, events := range [][]Event{{{}}, {{}, {Time: 1}}, {{}, {Time: 3, Decision: 1}, {Time: 5, Decision: 2, Confidence: 1}}} {
		buf, _ := Encode(events)
		f.Add(buf)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		rows, err := Decode(b)
		if err != nil {
			return
		}
		again, err := Encode(rows)
		if err != nil || !bytes.Equal(b, again) {
			t.Fatal("accepted noncanonical block")
		}
	})
}

func TestNoncanonicalV2(t *testing.T) {
	for _, tc := range []struct {
		width uint
		value uint64
	}{
		{1, 0}, {13, 2}, {13, 4095 - 2}, {14, 4096},
	} {
		w := bitWriter{dst: make([]byte, 34)}
		binary.BigEndian.PutUint16(w.dst, 3)
		w.put(0, 63)
		w.put(0, 3)
		w.put(15, 4)
		w.put(uint64(tc.width-1), 6)
		w.put(tc.value, tc.width)
		w.put(0, 3)
		if _, err := DecodeV2(w.finish()); err == nil {
			t.Fatalf("accepted width %d, value %d", tc.width, tc.value)
		}
	}
}

func FuzzCanonicalTimelineV2(f *testing.F) {
	for _, events := range [][]Event{{{}}, {{}, {Time: 1}}, {{}, {Time: 3, Decision: 1}, {Time: 999999, Decision: 2, Confidence: 1}}} {
		buf, _ := EncodeV2(events)
		f.Add(buf)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		rows, err := DecodeV2(b)
		if err != nil {
			return
		}
		again, err := EncodeV2(rows)
		if err != nil || !bytes.Equal(b, again) {
			t.Fatal("accepted noncanonical block")
		}
	})
}
