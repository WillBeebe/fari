package timeline

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"sync"
	"testing"
)

func TestLatestAcrossPages(t *testing.T) {
	rng := rand.New(rand.NewPCG(0, 404))
	for _, page := range []int{1, 3, 16, 128, MaxBlock} {
		want := make(map[uint64]Event)
		events := make([]Event, 1027)
		for i := range events {
			// A page can reset its clock. The latest match is defined by position.
			e := Event{Time: uint64(i % page), Observation: uint64(rng.IntN(503)), Decision: rng.Uint64(), Confidence: rng.Float64()}
			if i%31 == 0 {
				e.Confidence = math.Copysign(0, -1)
			}
			events[i], want[e.Observation] = e, e
		}
		data, err := Pack(events, page)
		if err != nil {
			t.Fatal(err)
		}
		idx, err := OpenIndex(data)
		if err != nil {
			t.Fatal(err)
		}
		if idx.Len() != len(events) {
			t.Fatal(idx.Len())
		}
		for key := uint64(0); key < 600; key++ {
			expected, found := want[key]
			got, ok, work, err := idx.Latest(key)
			if err != nil || ok != found || !bytes.Equal(Raw([]Event{got}), Raw([]Event{expected})) || work < 0 || work > len(events) || (found && work == 0) {
				t.Fatalf("page %d key %d: got %+v %v decoded=%d err=%v want %+v %v", page, key, got, ok, work, err, expected, found)
			}
		}
	}
}

func TestConcurrentLatest(t *testing.T) {
	rows := make([]Event, 256)
	for i := range rows {
		rows[i] = Event{Time: uint64(i), Observation: uint64(i % 12), Decision: uint64(i)}
	}
	packed, err := Pack(rows, 8)
	if err != nil {
		t.Fatal(err)
	}
	before := bytes.Clone(packed)
	index, err := OpenIndex(packed)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for i := range 128 {
		group.Go(func() {
			key := uint64(i % 12)
			got, ok, _, err := index.Latest(key)
			if err != nil || !ok || got.Decision != 255-(255-key)%12 {
				t.Errorf("key %d: got %+v %v %v", key, got, ok, err)
			}
		})
	}
	group.Wait()
	if !bytes.Equal(before, packed) {
		t.Fatal("read changed input")
	}
}

func TestPackInvalid(t *testing.T) {
	for _, tc := range []struct {
		rows []Event
		page int
	}{
		{[]Event{{}}, 0}, {[]Event{{}}, MaxBlock + 1}, {[]Event{{}}, -1},
		{[]Event{{Time: 2}, {Time: 1}}, 2}, {[]Event{{Confidence: math.NaN()}}, 1},
	} {
		if _, err := Pack(tc.rows, tc.page); err == nil {
			t.Fatal("accepted invalid source", tc)
		}
	}
}

func TestFingerprintCollisionsAndRecallWindow(t *testing.T) {
	// Multiplicative inverse modulo 2^64. The upper 32 product bits vanish.
	const collision uint64 = 0xf1de83e19937733d
	if fingerprint(collision) != fingerprint(0) {
		t.Fatal("fixture is not a collision")
	}
	rows := []Event{
		{Time: 42}, {Time: 43, Observation: 7}, {Time: 44, Decision: 2},
		{Time: 1, Decision: 3}, {Time: 2, Observation: collision}, {Time: 3, Observation: collision},
		{Time: 4, Observation: collision},
	}
	packed, err := Pack(rows, 3)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := OpenIndex(packed)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key            uint64
		from, at, work int
	}{
		{0, 0, 3, 4}, {0, 3, 3, 4}, {0, 4, -1, 4}, {collision, 0, 6, 1},
		{0, 7, -1, 0}, {77, 0, -1, 0},
	} {
		got, ok, work, err := idx.LatestFrom(tc.key, tc.from)
		if err != nil || ok != (tc.at >= 0) || work != tc.work || (ok && got != rows[tc.at]) {
			t.Fatalf("key %+v: got %+v %t %d %v", tc, got, ok, work, err)
		}
	}
	if got, ok, err := idx.LatestHot(0, rows); err != nil || !ok || got != rows[3] {
		t.Fatal("incorrect hot lookup", got, ok, err)
	}
	if _, _, err := idx.LatestHot(0, rows[:3]); err == nil {
		t.Fatal("accepted partial hot data")
	}
	for _, start := range []int{-1, 8} {
		if _, _, _, err := idx.LatestFrom(0, start); err == nil {
			t.Fatal("accepted invalid recall boundary")
		}
	}
}

func TestSeekRangeAndAt(t *testing.T) {
	rows := make([]Event, 10)
	for i := range rows {
		rows[i] = Event{Time: uint64(i), Observation: uint64(i)}
	}
	data, err := Pack(rows, 4)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := OpenIndex(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lo, hi, work int }{{0, 0, 0}, {1, 3, 4}, {1, 5, 8}, {4, 8, 4}, {2, 9, 10}, {7, 10, 6}, {8, 10, 2}, {10, 10, 0}} {
		got, work, err := idx.Range(tc.lo, tc.hi)
		if err != nil || work != tc.work || !bytes.Equal(Raw(got), Raw(rows[tc.lo:tc.hi])) {
			t.Fatalf("%+v: got %d rows, %d decoded (%v)", tc, len(got), work, err)
		}
		clear(got)
	}
	for i, want := range rows {
		e, work, err := idx.At(i)
		if err != nil || e != want || work != min(4, len(rows)-i/4*4) {
			t.Fatal(i, e, work, err)
		}
	}
	for _, bad := range []int{-1, len(rows)} {
		if _, _, err := idx.At(bad); err == nil {
			t.Fatal("accepted invalid row")
		}
	}
	for _, bounds := range [][2]int{{-1, 1}, {2, 1}, {0, len(rows) + 1}} {
		if _, _, err := idx.Range(bounds[0], bounds[1]); err == nil {
			t.Fatal("accepted invalid range")
		}
	}
}

func TestIndexMetadata(t *testing.T) {
	if _, err := Pack(nil, 1); err == nil {
		t.Fatal("accepted empty input")
	}
	rows := []Event{{}, {Observation: 1}, {Observation: 1}}
	good, err := Pack(rows, 2)
	if err != nil {
		t.Fatal(err)
	}
	reject := func(in []byte) {
		t.Helper()
		if _, err := OpenIndex(in); err == nil {
			t.Fatal("accepted malformed metadata")
		}
	}
	for i := range good {
		reject(good[:i])
	}
	reject(append(bytes.Clone(good), 0))
	const offsets = 16 + 3*8
	for _, field := range []struct {
		at    int
		value uint32
	}{
		{0, 0}, {4, math.MaxUint32}, {8, 0}, {12, 3}, {16, math.MaxUint32}, {20, 3},
		{20, 2}, // duplicated row with a different fingerprint
		{28, 2}, // duplicate composite key
		{offsets, 0}, {offsets + 4, math.MaxUint32}, {offsets + 8, 0},
	} {
		damaged := bytes.Clone(good)
		binary.LittleEndian.PutUint32(damaged[field.at:], field.value)
		reject(damaged)
	}
	damaged := bytes.Clone(good)
	damaged[offsets+12+1] = 1
	reject(damaged)
}

func TestSeekDefersPayloadValidation(t *testing.T) {
	rows := []Event{{Observation: 1, Confidence: 0.5}, {Observation: 2}}
	good, err := Pack(rows, 1)
	if err != nil {
		t.Fatal(err)
	}
	first := int(binary.LittleEndian.Uint32(good[16+len(rows)*8:]))
	for _, off := range []int{17, 26} {
		damaged := bytes.Clone(good)
		damaged[first+off] ^= 0x80 // observation mismatch, or invalid confidence
		idx, err := OpenIndex(damaged)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err = idx.Latest(1); err == nil {
			t.Fatal("accepted malformed candidate")
		}
		if got, ok, work, err := idx.Latest(2); err != nil || !ok || got != rows[1] || work != 1 {
			t.Fatal("unrelated lookup touched bad page")
		}
		if off == 26 {
			if _, _, err := idx.At(0); err == nil {
				t.Fatal("At accepted invalid page")
			}
			if _, _, err := idx.Range(0, 2); err == nil {
				t.Fatal("Range accepted invalid page")
			}
		}
	}
}
