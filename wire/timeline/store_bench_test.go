package timeline

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"testing"
)

// Choose a disk-backed TMPDIR when measuring fsync. Each trial starts
// from a warm compacted history. Only Stream8 grows it between iterations.
func BenchmarkStore(b *testing.B) {
	for _, n := range []int{736, 65536} {
		for _, op := range []string{"Read", "Append8", "ReadAppend8", "Sync8", "Stream8"} {
			b.Run(fmt.Sprintf("%d/%s", n, op), func(b *testing.B) {
				benchmarkHistory(b, n, op)
			})
		}
	}
}

func benchmarkHistory(b *testing.B, n int, op string) {
	rng := rand.New(rand.NewPCG(42, 23))
	rows := make([]Event, n+8)
	var stamp uint64
	for i := range rows {
		stamp += 10_000_000 + rng.Uint64N(8192)
		rows[i] = Event{stamp, uint64(i / 7 % 101), uint64(i / 37 % 29), rng.Float64()}
	}
	replay := Raw(rows)
	s := Store{Dir: b.TempDir(), Seat: "synthetic"}
	base, err := s.Sync(bytes.NewReader(replay[:32*n]))
	if err != nil || base.Events != uint64(n) {
		b.Fatal(base, err)
	}
	if op == "Stream8" {
		benchmarkStream(b, s, base, rows[n:])
		return
	}
	path, err := s.path()
	if err != nil {
		b.Fatal(err)
	}
	// A separate unlocked descriptor resets only the test fixture, between
	// operations. Store opens, locks, syncs and closes its own descriptors.
	reset, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer reset.Close()
	b.ReportAllocs()
	for b.Loop() {
		var got Head
		switch op {
		case "Read":
			got, err = s.Read(nil)
		case "Append8":
			got, err = s.Append(base.Digest, rows[n:])
		case "ReadAppend8":
			got, err = s.Read(nil)
			if err == nil {
				got, err = s.Append(got.Digest, rows[n:])
			}
		case "Sync8":
			got, err = s.Sync(bytes.NewReader(replay))
		}
		if err != nil {
			b.Fatal(err)
		}
		if op == "Read" {
			if got != base {
				b.Fatal("history changed")
			}
			continue
		}
		b.StopTimer()
		if got.Events != base.Events+8 || got.Blocks != base.Blocks+1 || got.Last != rows[n+7].Time || got.Digest == base.Digest {
			b.Fatal("wrong appended head", got)
		}
		if err = reset.Truncate(int64(base.FileBytes)); err != nil {
			b.Fatal(err)
		}
		if err = reset.Sync(); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
	b.ReportMetric(float64(base.FileBytes), "prefix-B")
	b.ReportMetric(float64(base.Blocks), "prefix-blocks")
}

// advancingBatches repeats a single batch with increasing timestamps.
// It retains only that batch, even if the benchmark calibrates to a large N.
type advancingBatches struct {
	raw    []byte
	offset int
	stride uint64
}

func (r *advancingBatches) Read(p []byte) (int, error) {
	if r.offset == len(r.raw) {
		for i := 0; i < len(r.raw); i += 32 {
			t := binary.LittleEndian.Uint64(r.raw[i:])
			binary.LittleEndian.PutUint64(r.raw[i:], t+r.stride)
		}
		r.offset = 0
	}
	n := copy(p, r.raw[r.offset:])
	r.offset += n
	return n, nil
}

// Measure from the verified opening acknowledgement to the last durable
// batch acknowledgement. This leaves the initial scan and final audit untimed.
func benchmarkStream(b *testing.B, s Store, base Head, tail []Event) {
	b.StopTimer()
	batches := &advancingBatches{raw: Raw(tail), stride: tail[len(tail)-1].Time - base.Last}
	input := io.LimitReader(batches, int64(b.N)*int64(len(batches.raw)))
	var last Head
	var count int
	b.ReportAllocs()
	err := s.Stream(base.Digest, len(tail), input, func(h Head) error {
		if count == 0 {
			if h != base {
				return fmt.Errorf("wrong opening head")
			}
			b.ResetTimer()
			b.StartTimer()
		} else {
			if h.Events != last.Events+uint64(len(tail)) || h.Blocks != last.Blocks+1 ||
				h.Last != last.Last+batches.stride || h.Digest == last.Digest {
				return fmt.Errorf("wrong durable head at batch %d", count)
			}
			if count == b.N {
				b.StopTimer()
			}
		}
		last = h
		count++
		return nil
	})
	if err != nil || count != b.N+1 {
		b.Fatal("stream acknowledgements", count, err)
	}
	if got, err := s.Read(nil); err != nil || got != last {
		b.Fatal("stream audit", got, err)
	}
	b.ReportMetric(float64(base.FileBytes), "prefix-B")
	b.ReportMetric(float64(base.Blocks), "prefix-blocks")
}

func BenchmarkStoreIncremental(b *testing.B) {
	rng := rand.New(rand.NewPCG(99, 77))
	seed := make([]Event, 65536)
	var ts uint64
	for i := range seed {
		ts += 1000
		seed[i] = Event{ts, uint64(i % 101), uint64(i % 29), rng.Float64()}
	}
	b.Run("AppendIndexedChain", func(b *testing.B) {
		s := Store{Dir: b.TempDir(), Seat: "inc"}
		head, err := s.AppendIndexedV1("", seed, 1024)
		if err != nil {
			b.Fatal(err)
		}
		batch := []Event{{Time: head.Last + 1, Observation: 42, Decision: 7, Confidence: 0.9}}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			batch[0].Time++
			head, err = s.AppendIndexedV1(head.Digest, batch, 1024)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("WindowReopen", func(b *testing.B) {
		s := Store{Dir: b.TempDir(), Seat: "win"}
		var head Head
		for i := 0; i < len(seed); i += 4096 {
			var err error
			head, err = s.AppendIndexed(head.Digest, seed[i:i+4096], 256)
			if err != nil {
				b.Fatal(err)
			}
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			w, err := s.Window(256)
			if err != nil || w.Head != head {
				b.Fatal(w, err)
			}
		}
	})
	b.Run("EncodeEarlyRaw65536", func(b *testing.B) {
		randomRows := makeIncompressibleEvents(65536, 1, 101)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			ver, blob, err := encodeOrRaw(randomRows, true)
			if err != nil || ver != "FTR2" || len(blob) != 32*len(randomRows) {
				b.Fatal(ver, len(blob), err)
			}
		}
	})
}
