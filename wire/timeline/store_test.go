package timeline

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func readFile(t *testing.T, s Store) []byte {
	t.Helper()
	path, err := s.path()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReplacedTimelineInvalidatesCacheAndIndex(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "reader"}
	head, err := s.Append("", windowEvents(8))
	if err != nil {
		t.Fatal(err)
	}
	path, err := s.path()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tlCacheGet(path); !ok {
		t.Fatal("missing initial cache entry")
	}
	// Keep size and mtime unchanged, but replace the original with a
	// different, damaged file. Neither cached state may authorize an append.
	replacement := path + ".next"
	data := readFile(t, s)
	data[len(data)-1] ^= 1
	if err := os.WriteFile(replacement, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(head.Digest, []Event{{Time: head.Last + 1}}); err == nil {
		t.Fatal("cache or index survived a damaged file replacement")
	}
}

func TestStoreResumePrefix(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "memory"), Seat: "ada"}
	if h, err := s.Read(nil); err != nil || h != (Head{}) {
		t.Fatal(h, err)
	}
	if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
		t.Fatal("read created missing directory")
	}
	events := make([]Event, MaxBlock+9)
	for i := range events {
		events[i] = Event{uint64(i) * 100000, uint64(i % 64), 1, .25}
	}
	events[0].Confidence = math.Copysign(0, -1)
	raw := Raw(events)
	// Simulate a stream interrupted after a complete block plus half a row.
	if _, err := s.Sync(bytes.NewReader(raw[:MaxBlock*32+16])); err == nil {
		t.Fatal("accepted incomplete final row")
	}
	part, err := s.Read(nil)
	if err != nil || part.Events != uint64(MaxBlock) || part.Blocks != 1 {
		t.Fatal(part, err)
	}
	h, err := s.Sync(bytes.NewReader(raw))
	if err != nil || h.Events != uint64(len(events)) || h.Blocks != 2 || h.Last != events[len(events)-1].Time || h.Digest == part.Digest {
		t.Fatal(h, err)
	}
	stable := readFile(t, s)
	if h.FileBytes != uint64(len(stable)) || h.PayloadBytes >= uint64(len(raw)) {
		t.Fatal("invalid accounting", h)
	}
	s = Store{Dir: s.Dir, Seat: s.Seat}
	if after, err := s.Sync(bytes.NewReader(raw)); err != nil || after != h {
		t.Fatal("retry", after, err)
	}
	different := bytes.Clone(raw)
	different[31] ^= 128 // +0.0 is numerically equal but differs in the sign bit.
	for _, bad := range [][]byte{nil, raw[:len(raw)-32], different, append(bytes.Clone(raw), 1)} {
		if _, err := s.Sync(bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted diverging prefix or incomplete tail")
		}
	}
	if !bytes.Equal(readFile(t, s), stable) {
		t.Fatal("changed file on rejected replay")
	}
	var replay []byte
	after, err := s.Read(func(rows []Event) error {
		replay = append(replay, Raw(rows)...)
		rows[len(rows)-1].Time = math.MaxInt64 // caller cannot change ordering or head
		return nil
	})
	if err != nil || after != h || !bytes.Equal(replay, raw) {
		t.Fatal("visitor affected chain", after, err)
	}
	stop := errors.New("stop reading")
	if _, err := s.Read(func([]Event) error { return stop }); !errors.Is(err, stop) {
		t.Fatal("lost visitor error", err)
	}
}

func TestStoreCAS(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "luna"}
	h, err := s.Append("", []Event{{Time: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(h.Digest, []Event{{Time: 2}}); err == nil {
		t.Fatal("time moved backwards")
	}
	if _, err := s.Append(h.Digest, []Event{{Time: 5}, {Time: 4}}); err == nil {
		t.Fatal("unordered block")
	}
	results := make(chan error, 2)
	ready := make(chan struct{})
	for i := range 2 {
		go func() {
			<-ready
			_, err := s.Append(h.Digest, []Event{{Time: 3, Decision: uint64(i)}})
			results <- err
		}()
	}
	close(ready)
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("one writer must win, got %v, %v", first, second)
	}
	next, err := s.Read(nil)
	if err != nil || next.Events != 2 || next.Blocks != 2 || next.Last != 3 || next.Digest == h.Digest {
		t.Fatal(next, err)
	}
}

func TestStoreDamagedOrWrongSeat(t *testing.T) {
	dir := t.TempDir()
	s := Store{Dir: dir, Seat: "somerville"}
	first, err := s.Append("", []Event{{Time: 1}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Append(first.Digest, []Event{{Time: 2}})
	if err != nil {
		t.Fatal(err)
	}
	all := readFile(t, s)
	if err := os.WriteFile(filepath.Join(dir, "ada.ftm"), all, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Dir: dir, Seat: "ada"}).Read(nil); err == nil {
		t.Fatal("read a different seat's timeline")
	}
	path, _ := s.path()
	reject := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Read(nil); err == nil {
			t.Fatal("accepted damaged block")
		}
		if _, err := s.Append(second.Digest, []Event{{Time: 3}}); err == nil {
			t.Fatal("wrote past damaged block")
		}
		if !bytes.Equal(data, readFile(t, s)) {
			t.Fatal("changed damaged file")
		}
	}
	reject(all[:3])
	reject(all[:len(all)-1])
	reject(all[first.FileBytes:]) // intact second block but missing predecessor
	reject(append(bytes.Clone(all), all[first.FileBytes:]...))
	for _, idx := range []int{0, 4, 8, 40, headerSize, len(all) - 1} {
		damaged := bytes.Clone(all)
		damaged[idx] ^= 255
		reject(damaged)
	}
	if first.PayloadBytes == 32 && second.PayloadBytes == 64 {
		// Deliberately rehash a malformed raw fallback payload to ensure that
		// an internally valid checksum cannot make the clock run backwards.
		damaged := bytes.Clone(all)
		offset := int(first.FileBytes)
		binary.LittleEndian.PutUint64(damaged[offset+headerSize:], 0)
		sum := sha256.Sum256(damaged[offset : len(all)-32])
		copy(damaged[len(all)-32:], sum[:])
		reject(damaged)
	}
}

func TestStorePrivatePaths(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"", "../other", "a/b", "a.ftm", "Ada"} {
		if _, err := (Store{Dir: dir, Seat: name}).Read(nil); err == nil {
			t.Fatalf("accepted seat %q", name)
		}
	}
	path := filepath.Join(dir, "original")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(dir, "alias.ftm")); err != nil {
		t.Fatal(err)
	}
	s := Store{Dir: dir, Seat: "alias"}
	if _, err := s.Read(nil); err == nil {
		t.Fatal("followed symlink")
	}
	if _, err := s.Append("", []Event{{Time: 1}}); err == nil {
		t.Fatal("wrote via symlink")
	}
	if err := os.Rename(path, filepath.Join(dir, "public.ftm")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "public.ftm"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Dir: dir, Seat: "public"}).Read(nil); err == nil {
		t.Fatal("opened public file")
	}
}

func TestStoreMigrationAndRawValidation(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "ada"}
	path, _ := s.path()
	rows := []Event{{Time: 3}, {Time: 4, Observation: 77}, {Time: 25000, Decision: 1}}
	// Build a v1 header independent of the current writer version.
	fixture := func(version string, payload []byte) {
		t.Helper()
		data := make([]byte, headerSize)
		copy(data, version)
		binary.BigEndian.PutUint32(data[4:], uint32(len(payload)))
		owner := s.identity()
		copy(data[8:40], owner[:])
		data = append(data, payload...)
		sum := sha256.Sum256(data)
		if err := os.WriteFile(path, append(data, sum[:]...), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range [][]byte{
		Raw([]Event{{Time: 2}, {Time: 1}}),
		Raw([]Event{{Confidence: math.NaN()}}),
		Raw(make([]Event, MaxBlock+1)),
		make([]byte, 33),
	} {
		fixture("FTR1", bad)
		if _, err := s.Read(nil); err == nil {
			t.Fatal("read invalid raw frame")
		}
	}
	v1, err := Encode(rows)
	if err != nil {
		t.Fatal(err)
	}
	fixture("FTM1", v1)
	initial, err := s.Read(nil)
	if err != nil {
		t.Fatal(err)
	}
	steady := make([]Event, 100)
	for i := range steady {
		steady[i].Time = initial.Last + uint64(i)*125000000
	}
	second, err := s.Append(initial.Digest, steady)
	if err != nil {
		t.Fatal(err)
	}
	last := []Event{{Time: second.Last, Observation: 1}}
	third, err := s.Append(second.Digest, last)
	if err != nil {
		t.Fatal(err)
	}
	data := readFile(t, s)
	if string(data[initial.FileBytes:][:4]) != "FTM2" || string(data[second.FileBytes:][:4]) != "FTR1" {
		t.Fatal("expected v2 compression then raw fallback")
	}
	all := append(append(rows, steady...), last...)
	if h, err := s.Sync(bytes.NewReader(Raw(all))); err != nil || h != third {
		t.Fatal("mixed version replay", h, err)
	}
}
