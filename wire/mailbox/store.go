// Package mailbox stores a bounded opaque snapshot per actor. It assumes a
// private local filesystem and cooperating writers on one host. The checksum
// detects damage and cross-actor copies. It does not authenticate a publisher
// or prove freshness against an adversary restoring an old snapshot.
package mailbox

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

var MaxBytes = limits.V0.MailboxBytes

const (
	// FMB1 | payload length (big endian) | previous digest | payload | digest
	header   = 8 + sha256.Size
	overhead = header + sha256.Size
)

var (
	validName    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	ErrBusy      = errors.New("mailbox already leased")
	ErrStale     = errors.New("mailbox head changed")
	ErrCorrupt   = errors.New("invalid mailbox snapshot")
	ErrUncertain = errors.New("mailbox commit uncertain: close, reopen and load before proceeding")
)

// Store holds an exclusive writer lease. The lock inode is separate from the
// snapshot and is never unlinked, including on Close.
type Store struct {
	mu        sync.Mutex
	root      *os.Root
	lock      *os.File
	name      string
	head      string
	uncertain bool
}

func private(info os.FileInfo, directory bool) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0077 != 0 {
		return false
	}
	if directory {
		return info.IsDir()
	}
	return info.Mode().IsRegular() && stat.Nlink == 1
}

// Only inspect or lock a private regular file. Reject links even when both
// ends lie under root. A dangling link must not look like an empty inbox.
func openRegular(root *os.Root, name string, flags int) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !private(before, false) {
		return nil, fmt.Errorf("expected a private regular file: %s", name)
	}
	f, err := root.OpenFile(name, flags|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err == nil && (!private(after, false) || !os.SameFile(before, after)) {
		err = errors.New("mailbox file changed while opening")
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Open creates a missing private directory. It never changes permissions on
// an existing directory and never waits for a competing writer.
func Open(dir, name string) (*Store, error) {
	if dir == "" || !validName.MatchString(name) {
		return nil, errors.New("expected a private directory and a lowercase actor name")
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !private(info, true) {
		return nil, errors.New("expected a private mailbox directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	pinned, err := root.Stat(".")
	if err != nil || !os.SameFile(info, pinned) {
		root.Close()
		return nil, errors.New("mailbox directory changed while opening")
	}
	lockName := name + ".lock"
	lock, err := root.OpenFile(lockName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		lock, err = openRegular(root, lockName, os.O_RDWR)
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		lock.Close()
		root.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, ErrBusy
		}
		return nil, err
	}
	s := &Store{root: root, lock: lock, name: name}
	if err := s.checkLease(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	err := errors.Join(s.root.Close(), s.lock.Close())
	s.root, s.lock = nil, nil
	return err
}

func (s *Store) checkLease() error {
	if s.lock == nil {
		return os.ErrClosed
	}
	if s.uncertain {
		return ErrUncertain
	}
	held, err := s.lock.Stat()
	if err != nil {
		return err
	}
	current, err := s.root.Lstat(s.name + ".lock")
	if err != nil || !private(held, false) || !os.SameFile(held, current) {
		return errors.New("mailbox lease file replaced")
	}
	return nil
}

func (s *Store) digest(body []byte) []byte {
	h := sha256.New()
	h.Write([]byte("fari/mailbox/1\x00" + s.name + "\x00"))
	h.Write(body)
	return h.Sum(nil)
}

// Load verifies the snapshot on disk. Only a new mailbox has an empty head.
// The caller owns the returned bytes.
func (s *Store) Load() ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

func (s *Store) load() ([]byte, string, error) {
	if err := s.checkLease(); err != nil {
		return nil, "", err
	}
	f, err := openRegular(s.root, s.name+".fmb", os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		if s.head != "" {
			return nil, "", ErrCorrupt
		}
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	frame, err := io.ReadAll(io.LimitReader(f, int64(MaxBytes)+overhead+1))
	if err != nil {
		return nil, "", err
	}
	if len(frame) < overhead || len(frame) > MaxBytes+overhead || string(frame[:4]) != "FMB1" ||
		binary.BigEndian.Uint32(frame[4:8]) != uint32(len(frame)-overhead) {
		return nil, "", ErrCorrupt
	}
	end := len(frame) - sha256.Size
	sum := s.digest(frame[:end])
	if !bytes.Equal(frame[end:], sum) {
		return nil, "", ErrCorrupt
	}
	head := hex.EncodeToString(sum)
	if s.head != "" && s.head != head {
		return nil, "", ErrStale
	}
	s.head = head
	return frame[header:end:end], head, nil
}

// Commit compares the expected head with the verified bytes on disk under
// the lease, even if the caller already loaded them. An uncertain result
// fences this handle. Never retry such a write without inspecting the store.
func (s *Store) Commit(expected string, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(data) > MaxBytes {
		return "", fmt.Errorf("mailbox exceeds %d MiB", MaxBytes>>20)
	}
	_, head, err := s.load()
	if err != nil {
		return "", err
	}
	if head != expected {
		return "", ErrStale
	}
	frame := make([]byte, header+len(data), overhead+len(data))
	copy(frame, "FMB1")
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(data)))
	if head != "" {
		if _, err := hex.Decode(frame[8:header], []byte(head)); err != nil {
			return "", err
		}
	}
	copy(frame[header:], data)
	sum := s.digest(frame)
	frame = append(frame, sum...)
	temp := "." + s.name + "." + rand.Text() + ".tmp"
	f, err := s.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer s.root.Remove(temp)
	if _, err = f.Write(frame); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if err := s.checkLease(); err != nil {
		return "", err
	}
	dir, err := s.root.Open(".")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	s.uncertain = true
	if err := s.root.Rename(temp, s.name+".fmb"); err != nil {
		return "", errors.Join(ErrUncertain, err)
	}
	if err := dir.Sync(); err != nil {
		return "", errors.Join(ErrUncertain, err)
	}
	s.uncertain = false
	s.head = hex.EncodeToString(sum)
	return s.head, nil
}
