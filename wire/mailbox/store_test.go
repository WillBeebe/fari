package mailbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func opened(t *testing.T, dir, name string) *Store {
	t.Helper()
	s, err := Open(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func committed(t *testing.T, s *Store, head string, data []byte) string {
	t.Helper()
	next, err := s.Commit(head, data)
	if err != nil || len(next) != 64 || next == head {
		t.Fatal(next, err)
	}
	return next
}

func loadExact(t *testing.T, s *Store, want []byte, head string) {
	t.Helper()
	got, h, err := s.Load()
	if err != nil || h != head || !bytes.Equal(got, want) || head == "" && got != nil {
		t.Fatalf("got %d bytes at %q: %v", len(got), h, err)
	}
}

func TestRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inboxes")
	a := opened(t, dir, "ada")
	loadExact(t, a, nil, "")
	if other, err := Open(dir, "ada"); other != nil || !errors.Is(err, ErrBusy) {
		t.Fatal("second writer", err)
	}
	b := opened(t, dir, "luna")
	payload := []byte{0xff, 0, 1, 2}
	original := bytes.Clone(payload)
	h1 := committed(t, a, "", payload)
	if h := committed(t, b, "", payload); h == h1 {
		t.Fatal("digest did not bind actor name")
	}
	clear(payload)
	read, _, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	clear(read)
	loadExact(t, a, original, h1)
	h2 := committed(t, a, h1, original)
	frame, err := os.ReadFile(filepath.Join(dir, "ada.fmb"))
	if err != nil || hex.EncodeToString(frame[8:header]) != h1 {
		t.Fatal("lost previous head", err)
	}
	for _, stale := range []string{"", "bad", h1} {
		if _, err := a.Commit(stale, nil); !errors.Is(err, ErrStale) {
			t.Fatal("accepted stale head", err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Load(); !errors.Is(err, os.ErrClosed) {
		t.Fatal("load after close", err)
	}
	if _, err := a.Commit(h2, nil); !errors.Is(err, os.ErrClosed) {
		t.Fatal("commit after close", err)
	}
	a = opened(t, dir, "ada")
	loadExact(t, a, original, h2)
	max := bytes.Repeat([]byte{0x5a}, MaxBytes)
	h3 := committed(t, a, h2, max)
	if _, err := a.Commit(h3, make([]byte, MaxBytes+1)); err == nil {
		t.Fatal("accepted oversized data")
	}
	loadExact(t, a, max, h3)
	empty := committed(t, a, h3, nil)
	loadExact(t, a, nil, empty)
	for _, path := range []string{dir, filepath.Join(dir, "ada.lock"), filepath.Join(dir, "ada.fmb")} {
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("not private", path, err)
		}
	}
}

func TestConcurrentCAS(t *testing.T) {
	s := opened(t, filepath.Join(t.TempDir(), "private"), "neo")
	head := committed(t, s, "", []byte("before"))
	type result struct {
		data []byte
		head string
		err  error
	}
	results := make(chan result, 2)
	ready := make(chan struct{})
	for _, data := range [][]byte{[]byte("left"), []byte("right")} {
		go func() {
			<-ready
			h, err := s.Commit(head, data)
			results <- result{data, h, err}
		}()
	}
	close(ready)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrStale) {
		t.Fatal(winner.err, loser.err)
	}
	loadExact(t, s, winner.data, winner.head)
}

func TestProcessLeaseSurvivesUntilExit(t *testing.T) {
	const childKey = "FARI_TEST_MAILBOX_CHILD"
	if dir := os.Getenv(childKey); dir != "" {
		s := opened(t, dir, "luna")
		head := committed(t, s, "", []byte("durable"))
		fmt.Println(head)
		// The parent kills this process before Close can run.
		_, _ = io.ReadFull(os.Stdin, make([]byte, 1))
		t.Fatal("parent closed the pipe")
	}
	dir := filepath.Join(t.TempDir(), "private")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessLeaseSurvivesUntilExit$")
	cmd.Env = append(os.Environ(), childKey+"="+dir)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	head, err := bufio.NewReader(out).ReadString('\n')
	head = strings.TrimSpace(head)
	if err != nil || len(head) != 64 {
		t.Fatal("child", head, err)
	}
	if _, err := Open(dir, "luna"); !errors.Is(err, ErrBusy) {
		t.Fatal("no process exclusion", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected forced shutdown")
	}
	s := opened(t, dir, "luna")
	loadExact(t, s, []byte("durable"), head)
	committed(t, s, head, []byte("resumed"))
}

func TestDamageAndCrossActorCopy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	s := opened(t, dir, "ada")
	h := committed(t, s, "", []byte("before"))
	path := filepath.Join(dir, "ada.fmb")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "neo.fmb"), good, 0600); err != nil {
		t.Fatal(err)
	}
	foreign := opened(t, dir, "neo")
	if _, _, err := foreign.Load(); !errors.Is(err, ErrCorrupt) {
		t.Fatal("accepted foreign frame", err)
	}
	reject := func(bad []byte) {
		t.Helper()
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Load(); !errors.Is(err, ErrCorrupt) {
			t.Fatal("accepted corruption", err)
		}
		if _, err := s.Commit(h, nil); !errors.Is(err, ErrCorrupt) {
			t.Fatal("wrote past damage", err)
		}
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(bad, now) {
			t.Fatal("damaged bytes changed", err)
		}
	}
	for _, at := range []int{0, 4, 8, header, len(good) - 1} {
		bad := bytes.Clone(good)
		bad[at] ^= 255
		reject(bad)
	}
	reject(nil)
	reject(good[:len(good)-1])
	reject(append(bytes.Clone(good), 0))
	reject(make([]byte, MaxBytes+overhead+1))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit("", nil); !errors.Is(err, ErrCorrupt) {
		t.Fatal("reinitialized missing data", err)
	}
}

func TestPrivateDirectoryAndFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	for _, bad := range []string{"", "../a", "Ada", "a-b", "1", strings.Repeat("a", 65)} {
		if _, err := Open(dir, bad); err == nil {
			t.Fatal("accepted actor", bad)
		}
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "ada"); err == nil {
		t.Fatal("accepted public directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, dir+"-alias"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir+"-alias", "ada"); err == nil {
		t.Fatal("followed directory symlink")
	}
	if err := os.Symlink("missing", filepath.Join(dir, "ada.lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "ada"); err == nil {
		t.Fatal("followed lock symlink")
	}
	s := opened(t, dir, "neo")
	path := filepath.Join(dir, "neo.fmb")
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit("", nil); err == nil {
		t.Fatal("replaced dangling symlink")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	h := committed(t, s, "", []byte("original"))
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(); err == nil {
		t.Fatal("read public data")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, path+".copy"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(h, nil); err == nil {
		t.Fatal("accepted hard link")
	}
	if err := os.Remove(path + ".copy"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "neo.lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(h, nil); err == nil {
		t.Fatal("accepted lost lease")
	}
}

func openPoolHelper(t *testing.T, dir, name string, v1 bool) *PoolStore {
	t.Helper()
	var (
		p   *PoolStore
		err error
	)
	if v1 {
		p, err = OpenPoolV1(dir, name)
	} else {
		p, err = OpenPool(dir, name)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	return p
}

func poolCommitHelper(t *testing.T, p *PoolStore, member, expected string, data []byte) string {
	t.Helper()
	next, err := p.Commit(member, expected, data)
	if err != nil || len(next) != 64 || next == expected {
		t.Fatalf("commit %s: head=%q err=%v", member, next, err)
	}
	return next
}

func poolLoadExact(t *testing.T, p *PoolStore, member string, want []byte, head string) {
	t.Helper()
	got, h, err := p.Load(member)
	if err != nil || h != head || !bytes.Equal(got, want) || (head == "" && got != nil) {
		t.Fatalf("load %s: got %d bytes head=%q (want %d bytes head=%q) err=%v", member, len(got), h, len(want), head, err)
	}
}

func TestSingleActorV0AndV1Caps(t *testing.T) {
	if MaxBytes != limits.V0.MailboxBytes || MaxBytes != 1<<20 {
		t.Fatalf("unexpected v0 MaxBytes: %d", MaxBytes)
	}
	dir := filepath.Join(t.TempDir(), "single")
	s0 := opened(t, dir, "vzero")
	exact0 := bytes.Repeat([]byte{0x11}, limits.V0.MailboxBytes)
	h0 := committed(t, s0, "", exact0)
	if _, err := s0.Commit(h0, make([]byte, limits.V0.MailboxBytes+1)); !errors.Is(err, ErrFull) {
		t.Fatalf("expected ErrFull on v0 overflow, got %v", err)
	}
	loadExact(t, s0, exact0, h0)
	if err := s0.Close(); err != nil {
		t.Fatal(err)
	}

	s1, err := OpenV1(dir, "vone")
	if err != nil {
		t.Fatal(err)
	}
	exact1 := bytes.Repeat([]byte{0x22}, limits.V1.MailboxBytes)
	h1 := committed(t, s1, "", exact1)
	if _, err := s1.Commit(h1, make([]byte, limits.V1.MailboxBytes+1)); !errors.Is(err, ErrFull) {
		t.Fatalf("expected ErrFull on v1 overflow, got %v", err)
	}
	loadExact(t, s1, exact1, h1)
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}

	// v0 Open must reject a >1 MiB FMB1 file written under v1.
	reopen0 := opened(t, dir, "vone")
	if _, _, err := reopen0.Load(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("expected ErrCorrupt reading 16 MiB file with v0 Open, got %v", err)
	}
}

func TestPoolSizeCapsV0AndV1(t *testing.T) {
	cases := []struct {
		name string
		v1   bool
		want int
	}{
		{name: "v0_1mib", v1: false, want: limits.V0.MailboxBytes},
		{name: "v1_16mib", v1: true, want: limits.V1.MailboxBytes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "pool")
			p := openPoolHelper(t, dir, "choir", tc.v1)
			if p.Limit() != tc.want {
				t.Fatalf("limit=%d want %d", p.Limit(), tc.want)
			}
			// Seed one small record first so we test the exact cumulative boundary.
			seed := []byte("seed")
			h0 := poolCommitHelper(t, p, "choir[0]", "", seed)
			firstSize, err := p.Size()
			if err != nil {
				t.Fatal(err)
			}
			if firstSize != int64(PoolFrameSize("choir[0]", len(seed))) {
				t.Fatalf("size=%d want %d", firstSize, PoolFrameSize("choir[0]", len(seed)))
			}
			remPayload := tc.want - int(firstSize) - PoolFrameSize("choir[1]", 0)
			if remPayload <= 0 {
				t.Fatalf("unexpected remaining payload %d", remPayload)
			}
			// +1 byte past cap must be rejected without modifying the file or prior record.
			over := make([]byte, remPayload+1)
			if _, err := p.Commit("choir[1]", "", over); !errors.Is(err, ErrFull) {
				t.Fatalf("expected ErrFull for cap+1, got %v", err)
			}
			if sz, err := p.Size(); err != nil || sz != firstSize {
				t.Fatalf("size changed on overflow: %d %v (want %d)", sz, err, firstSize)
			}
			poolLoadExact(t, p, "choir[0]", seed, h0)
			poolLoadExact(t, p, "choir[1]", nil, "")

			// Exact cap must succeed.
			exact := bytes.Repeat([]byte{0x7c}, remPayload)
			h1 := poolCommitHelper(t, p, "choir[1]", "", exact)
			if sz, err := p.Size(); err != nil || sz != int64(tc.want) {
				t.Fatalf("size=%d err=%v want %d", sz, err, tc.want)
			}
			// Even an empty record past the exact cap must be rejected.
			if _, err := p.Commit("choir[2]", "", nil); !errors.Is(err, ErrFull) {
				t.Fatalf("expected ErrFull past exact cap, got %v", err)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			// Idempotent close.
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			// Verify persistence across reopen and verify exact file size on disk.
			logPath := filepath.Join(dir, "choir.fmp")
			info, err := os.Stat(logPath)
			if err != nil || info.Size() != int64(tc.want) {
				t.Fatalf("on-disk size=%v err=%v want %d", info, err, tc.want)
			}
			p2 := openPoolHelper(t, dir, "choir", tc.v1)
			poolLoadExact(t, p2, "choir[0]", seed, h0)
			poolLoadExact(t, p2, "choir[1]", exact, h1)
			poolLoadExact(t, p2, "choir[2]", nil, "")
		})
	}
	// Invalid explicit limits are rejected.
	dir := filepath.Join(t.TempDir(), "bad")
	for _, bad := range []int{-1, 0, limits.V1.MailboxBytes + 1} {
		if _, err := OpenPoolWithLimit(dir, "choir", bad); err == nil {
			t.Fatalf("accepted invalid limit %d", bad)
		}
	}
}

func TestPoolV0RejectsOversizedV1Log(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cross")
	p1 := openPoolHelper(t, dir, "choir", true)
	big := bytes.Repeat([]byte{'a'}, limits.V0.MailboxBytes)
	poolCommitHelper(t, p1, "choir[0]", "", big)
	if err := p1.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPool(dir, "choir"); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("expected ErrCorrupt opening >1 MiB pool log under v0, got %v", err)
	}
}

func TestPoolThousandMembersSingleLogFileAndReopen(t *testing.T) {
	const members = 1000
	dir := filepath.Join(t.TempDir(), "many")
	p := openPoolHelper(t, dir, "choir", true)
	entries := make([]PoolEntry, members)
	want := make([][]byte, members)
	for i := range members {
		data := fmt.Appendf(nil, "member=%d:v1", i)
		want[i] = data
		entries[i] = PoolEntry{Member: fmt.Sprintf("choir[%d]", i), Expected: "", Data: data}
	}
	heads, err := p.CommitBatch(entries)
	if err != nil || len(heads) != members {
		t.Fatalf("CommitBatch: len=%d err=%v", len(heads), err)
	}
	// Update a subset across multiple generations.
	for _, idx := range []int{0, 17, 255, 512, 999} {
		member := fmt.Sprintf("choir[%d]", idx)
		nextData := fmt.Appendf(nil, "member=%d:v2", idx)
		heads[idx] = poolCommitHelper(t, p, member, heads[idx], nextData)
		want[idx] = nextData
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	// Confirm exactly one log file (.fmp) and one lock file (.lock) exist.
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var logCount int
	for _, de := range dirEntries {
		names = append(names, de.Name())
		if strings.HasSuffix(de.Name(), ".fmp") {
			logCount++
		}
	}
	slices.Sort(names)
	if logCount != 1 || !slices.Equal(names, []string{"choir.fmp", "choir.lock"}) {
		t.Fatalf("unexpected files for %d-member pool: %v (logCount=%d)", members, names, logCount)
	}
	// Reopen and verify all 1,000 members replay cleanly.
	p2 := openPoolHelper(t, dir, "choir", true)
	gotMembers, err := p2.Members()
	if err != nil || len(gotMembers) != members {
		t.Fatalf("Members: len=%d err=%v", len(gotMembers), err)
	}
	for i := range members {
		member := fmt.Sprintf("choir[%d]", i)
		poolLoadExact(t, p2, member, want[i], heads[i])
	}
}

func TestPoolConcurrentInterleavedAppendsAndCAS(t *testing.T) {
	const workers = 32
	const rounds = 4
	dir := filepath.Join(t.TempDir(), "conc")
	p := openPoolHelper(t, dir, "choir", true)

	// Distinct members concurrently append interleaved records.
	finalHeads := make([]string, workers)
	finalData := make([][]byte, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			m := p.Member(fmt.Sprintf("choir[%d]", id))
			defer m.Close()
			head := ""
			for r := range rounds {
				payload := fmt.Appendf(nil, "w=%d:r=%d", id, r)
				next, err := m.Commit(head, payload)
				if err != nil {
					errs <- err
					return
				}
				got, gh, err := m.Load()
				if err != nil || gh != next || !bytes.Equal(got, payload) {
					errs <- fmt.Errorf("w=%d r=%d mismatch: got=%q gh=%q err=%v", id, r, got, gh, err)
					return
				}
				head = next
				finalData[id] = payload
			}
			finalHeads[id] = head
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Competing CAS on the same member: exactly one wins, the other gets ErrStale.
	target := "choir[0]"
	base := finalHeads[0]
	type res struct {
		data []byte
		head string
		err  error
	}
	ch := make(chan res, 2)
	start := make(chan struct{})
	for _, d := range [][]byte{[]byte("left"), []byte("right")} {
		go func(data []byte) {
			<-start
			h, err := p.Commit(target, base, data)
			ch <- res{data, h, err}
		}(d)
	}
	close(start)
	a, b := <-ch, <-ch
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, ErrStale) {
		t.Fatalf("CAS results: a=%v b=%v", a.err, b.err)
	}
	finalHeads[0] = a.head
	finalData[0] = a.data

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p2 := openPoolHelper(t, dir, "choir", true)
	for i := range workers {
		poolLoadExact(t, p2, fmt.Sprintf("choir[%d]", i), finalData[i], finalHeads[i])
	}
}

func TestPoolTruncatedTailRecoveryAndCorruption(t *testing.T) {
	baseDir := filepath.Join(t.TempDir(), "base")
	p := openPoolHelper(t, baseDir, "choir", true)
	h0 := poolCommitHelper(t, p, "choir[0]", "", []byte("alpha"))
	h1 := poolCommitHelper(t, p, "choir[1]", "", []byte("beta"))
	goodPrefixLen, err := p.Size()
	if err != nil {
		t.Fatal(err)
	}
	_ = poolCommitHelper(t, p, "choir[0]", h0, []byte("alpha-second-record"))
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	fullLog, err := os.ReadFile(filepath.Join(baseDir, "choir.fmp"))
	if err != nil {
		t.Fatal(err)
	}
	// Truncating anywhere strictly inside the trailing record recovers the prefix.
	for cut := int(goodPrefixLen) + 1; cut < len(fullLog); cut++ {
		dir := filepath.Join(t.TempDir(), fmt.Sprintf("cut-%d", cut))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(dir, "choir.fmp")
		if err := os.WriteFile(logPath, fullLog[:cut], 0600); err != nil {
			t.Fatal(err)
		}
		rp, err := OpenPoolV1(dir, "choir")
		if err != nil {
			t.Fatalf("cut=%d: reopen failed: %v", cut, err)
		}
		poolLoadExact(t, rp, "choir[0]", []byte("alpha"), h0)
		poolLoadExact(t, rp, "choir[1]", []byte("beta"), h1)
		if sz, err := rp.Size(); err != nil || sz != goodPrefixLen {
			t.Fatalf("cut=%d: size=%d err=%v want %d", cut, sz, err, goodPrefixLen)
		}
		// Appending after recovery works and persists.
		hNext := poolCommitHelper(t, rp, "choir[0]", h0, []byte("recovered"))
		if err := rp.Close(); err != nil {
			t.Fatal(err)
		}
		rp2, err := OpenPoolV1(dir, "choir")
		if err != nil {
			t.Fatalf("cut=%d: second reopen failed: %v", cut, err)
		}
		poolLoadExact(t, rp2, "choir[0]", []byte("recovered"), hNext)
		poolLoadExact(t, rp2, "choir[1]", []byte("beta"), h1)
		if err := rp2.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// Truncating the very first record yields an empty log of size 0.
	firstDir := filepath.Join(t.TempDir(), "first")
	if err := os.MkdirAll(firstDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(firstDir, "choir.fmp"), fullLog[:10], 0600); err != nil {
		t.Fatal(err)
	}
	fp := openPoolHelper(t, firstDir, "choir", true)
	if sz, err := fp.Size(); err != nil || sz != 0 {
		t.Fatalf("first-record truncate size=%d err=%v want 0", sz, err)
	}
	poolLoadExact(t, fp, "choir[0]", nil, "")

	// Complete-record corruption (mid-log and final record), trailing non-FMP1 garbage,
	// and cross-pool copies must return ErrCorrupt without modifying bytes on disk.
	expectCorrupt := func(label, poolName string, raw []byte) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), label)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(dir, poolName+".fmp")
		if err := os.WriteFile(logPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenPoolV1(dir, poolName); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: expected ErrCorrupt, got %v", label, err)
		}
		after, err := os.ReadFile(logPath)
		if err != nil || !bytes.Equal(after, raw) {
			t.Fatalf("%s: corrupt file was modified", label)
		}
	}
	midFlip := bytes.Clone(fullLog)
	midFlip[poolHeader+10] ^= 0xff
	expectCorrupt("mid-flip", "choir", midFlip)

	tailFlip := bytes.Clone(fullLog)
	tailFlip[len(tailFlip)-1] ^= 0xff
	expectCorrupt("tail-flip", "choir", tailFlip)

	expectCorrupt("trailing-garbage", "choir", append(bytes.Clone(fullLog), 0x00))
	expectCorrupt("cross-pool", "other", fullLog)
}

func TestPoolLeaseSecurityAndMemberClose(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sec")
	for _, bad := range []string{"", "../p", "Pool", "a[0]", strings.Repeat("a", 65)} {
		if _, err := OpenPool(dir, bad); err == nil {
			t.Fatalf("accepted bad pool name %q", bad)
		}
	}
	p := openPoolHelper(t, dir, "choir", true)
	if _, err := OpenPool(dir, "choir"); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy for duplicate pool open, got %v", err)
	}
	for _, badMember := range []string{"", "../x", "Bad", "choir[01]", "choir[-1]", strings.Repeat("a", 62) + "[0]"} {
		if _, err := p.Commit(badMember, "", []byte("x")); err == nil {
			t.Fatalf("accepted bad member %q", badMember)
		}
	}
	// Closing one PoolMember view does not close the shared PoolStore.
	m0 := p.Member("choir[0]")
	m1 := p.Member("choir[1]")
	if _, err := m0.Commit("", []byte("zero")); err != nil {
		t.Fatal(err)
	}
	if err := m0.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m0.Load(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closed member Load: %v", err)
	}
	if _, err := m0.Commit("", []byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closed member Commit: %v", err)
	}
	if _, err := m1.Commit("", []byte("one")); err != nil {
		t.Fatalf("sibling member failed after peer view close: %v", err)
	}
	// CommitBatch rejects overflow, stale head, and duplicate member without writing.
	before, err := p.Size()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.CommitBatch([]PoolEntry{
		{Member: "choir[2]", Expected: "", Data: []byte("ok")},
		{Member: "choir[2]", Expected: "", Data: []byte("dup")},
	}); err == nil {
		t.Fatal("accepted duplicate member in CommitBatch")
	}
	if _, err := p.CommitBatch([]PoolEntry{
		{Member: "choir[2]", Expected: "", Data: []byte("ok")},
		{Member: "choir[0]", Expected: "", Data: []byte("stale")},
	}); !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale in CommitBatch, got %v", err)
	}
	if _, err := p.CommitBatch([]PoolEntry{
		{Member: "choir[2]", Expected: "", Data: make([]byte, limits.V1.MailboxBytes)},
	}); !errors.Is(err, ErrFull) {
		t.Fatalf("expected ErrFull in CommitBatch, got %v", err)
	}
	if after, err := p.Size(); err != nil || after != before {
		t.Fatalf("CommitBatch mutated log on failure: %d vs %d (%v)", after, before, err)
	}
	// Caller mutating input or returned payload cannot corrupt stored bytes.
	in := []byte("immutable")
	h2 := poolCommitHelper(t, p, "choir[2]", "", in)
	clear(in)
	got, _, err := p.Load("choir[2]")
	if err != nil {
		t.Fatal(err)
	}
	clear(got)
	poolLoadExact(t, p, "choir[2]", []byte("immutable"), h2)
	// Permissions and symlink/hardlink checks on the log file.
	logPath := filepath.Join(dir, "choir.fmp")
	info, err := os.Lstat(logPath)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("pool log not private: %v %v", info, err)
	}
	if err := os.Chmod(logPath, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Load("choir[0]"); err == nil {
		t.Fatal("loaded public pool log")
	}
	if err := os.Chmod(logPath, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(logPath, logPath+".copy"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Commit("choir[3]", "", []byte("x")); err == nil {
		t.Fatal("committed to hard-linked pool log")
	}
	if err := os.Remove(logPath + ".copy"); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Load("choir[0]"); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Load after Close: %v", err)
	}
	if _, err := p.Commit("choir[0]", "", nil); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Commit after Close: %v", err)
	}
	// Dangling symlink at .fmp is rejected on OpenPool.
	symDir := filepath.Join(t.TempDir(), "sym")
	if err := os.MkdirAll(symDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(symDir, "choir.fmp")); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPool(symDir, "choir"); err == nil {
		t.Fatal("followed dangling pool log symlink")
	}
}
