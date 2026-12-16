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
	"strings"
	"testing"
	"time"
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
