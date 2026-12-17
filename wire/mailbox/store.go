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
	"slices"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

var MaxBytes = limits.V0.MailboxBytes

const (
	// FMB1 | payload length (big endian) | previous digest | payload | digest
	header   = 8 + sha256.Size
	overhead = header + sha256.Size

	// FMP1 | member len (uint16 BE) | flags (uint16 BE, 0) | payload len (uint32 BE) |
	// previous member digest (32B) | member | payload | digest (32B)
	poolMagic    = "FMP1"
	poolHeader   = 12 + sha256.Size
	poolOverhead = poolHeader + sha256.Size
)

var (
	validName    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	validIndexed = regexp.MustCompile(`^[a-z][a-z0-9_]*\[(0|[1-9][0-9]*)\]$`)
	ErrBusy      = errors.New("mailbox already leased")
	ErrStale     = errors.New("mailbox head changed")
	ErrCorrupt   = errors.New("invalid mailbox snapshot")
	ErrFull      = errors.New("mailbox exceeds size limit")
	ErrUncertain = errors.New("mailbox commit uncertain: close, reopen and load before proceeding")
)

func validPoolMember(member string) bool {
	return len(member) > 0 && len(member) <= 64 && (validName.MatchString(member) || validIndexed.MatchString(member))
}

// PoolFrameSize returns the encoded on-disk byte length of one FMP1 pool log
// record for member and payloadLen bytes of payload.
func PoolFrameSize(member string, payloadLen int) int {
	return poolOverhead + len(member) + payloadLen
}

// Store holds an exclusive writer lease. The lock inode is separate from the
// snapshot and is never unlinked, including on Close.
type Store struct {
	mu        sync.Mutex
	root      *os.Root
	lock      *os.File
	name      string
	head      string
	maxBytes  int
	uncertain bool
}

func (s *Store) limit() int {
	if s.maxBytes > 0 {
		return s.maxBytes
	}
	return MaxBytes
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

func openRootAndLock(dir, lockName string) (*os.Root, *os.File, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !private(info, true) {
		return nil, nil, errors.New("expected a private mailbox directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, err
	}
	pinned, err := root.Stat(".")
	if err != nil || !os.SameFile(info, pinned) {
		root.Close()
		return nil, nil, errors.New("mailbox directory changed while opening")
	}
	lock, err := root.OpenFile(lockName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		lock, err = openRegular(root, lockName, os.O_RDWR)
	}
	if err != nil {
		root.Close()
		return nil, nil, err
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
			return nil, nil, ErrBusy
		}
		return nil, nil, err
	}
	return root, lock, nil
}

func checkLeaseFile(root *os.Root, lock *os.File, lockName string, uncertain bool) error {
	if lock == nil {
		return os.ErrClosed
	}
	if uncertain {
		return ErrUncertain
	}
	held, err := lock.Stat()
	if err != nil {
		return err
	}
	current, err := root.Lstat(lockName)
	if err != nil || !private(held, false) || !os.SameFile(held, current) {
		return errors.New("mailbox lease file replaced")
	}
	return nil
}

func syncDir(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Open creates a missing private directory. It never changes permissions on
// an existing directory and never waits for a competing writer.
func Open(dir, name string) (*Store, error) {
	return openStore(dir, name, 0)
}

// OpenV1 opens a single-actor snapshot store with the Fari 2 payload cap
// (limits.V1.MailboxBytes, 16 MiB). The on-disk FMB1 frame format is unchanged.
func OpenV1(dir, name string) (*Store, error) {
	return openStore(dir, name, limits.V1.MailboxBytes)
}

func openStore(dir, name string, maxBytes int) (*Store, error) {
	if dir == "" || !validName.MatchString(name) {
		return nil, errors.New("expected a private directory and a lowercase actor name")
	}
	root, lock, err := openRootAndLock(dir, name+".lock")
	if err != nil {
		return nil, err
	}
	s := &Store{root: root, lock: lock, name: name, maxBytes: maxBytes}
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
	return checkLeaseFile(s.root, s.lock, s.name+".lock", s.uncertain)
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
	limit := s.limit()
	frame, err := io.ReadAll(io.LimitReader(f, int64(limit)+overhead+1))
	if err != nil {
		return nil, "", err
	}
	if len(frame) < overhead || len(frame) > limit+overhead || string(frame[:4]) != "FMB1" ||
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
	limit := s.limit()
	if len(data) > limit {
		return "", fmt.Errorf("%w: mailbox exceeds %d MiB", ErrFull, limit>>20)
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

// PoolEntry is one per-member commit supplied to PoolStore.CommitBatch.
type PoolEntry struct {
	Member   string
	Expected string
	Data     []byte
}

type poolEntry struct {
	offset     int64
	frameLen   int
	memberLen  int
	payloadLen int
	digest     [sha256.Size]byte
	head       string
}

// PoolStore shares one private append-only FMP1 log file (<name>.fmp) and one
// exclusive lock file (<name>.lock) across every member of an actor pool. Each
// member maintains an independent SHA-256 hash chain and compare-and-swap head.
// The configured cap bounds the total append-only log file size in bytes
// (including per-record framing); writes that would exceed the cap are rejected
// with ErrFull before modifying the log.
type PoolStore struct {
	mu        sync.Mutex
	root      *os.Root
	lock      *os.File
	log       *os.File
	name      string
	maxBytes  int
	size      int64
	index     map[string]poolEntry
	uncertain bool
}

// OpenPool opens a shared append-only pool mailbox store capped at
// limits.V0.MailboxBytes (1 MiB).
func OpenPool(dir, name string) (*PoolStore, error) {
	return OpenPoolWithLimit(dir, name, limits.V0.MailboxBytes)
}

// OpenPoolV1 opens a shared append-only pool mailbox store capped at
// limits.V1.MailboxBytes (16 MiB) for Fari 2.
func OpenPoolV1(dir, name string) (*PoolStore, error) {
	return OpenPoolWithLimit(dir, name, limits.V1.MailboxBytes)
}

// OpenPoolWithLimit opens or creates a shared append-only pool mailbox store
// with total log file size capped at maxBytes (1 .. limits.V1.MailboxBytes).
//
// On open, the log is replayed from offset 0. Any complete record with a bad
// magic, invalid member name, broken per-member chain, or mismatched SHA-256
// digest returns ErrCorrupt without modifying the file (including on the final
// record). An incomplete trailing FMP1 record (EOF before the declared frame
// end, matching the FMP1 header prefix and fitting within maxBytes) is trimmed
// back to the last committed record boundary and synced.
func OpenPoolWithLimit(dir, name string, maxBytes int) (*PoolStore, error) {
	if dir == "" || !validName.MatchString(name) {
		return nil, errors.New("expected a private directory and a lowercase pool name")
	}
	if maxBytes < 1 || maxBytes > limits.V1.MailboxBytes {
		return nil, fmt.Errorf("pool mailbox limit %d out of range [1, %d]", maxBytes, limits.V1.MailboxBytes)
	}
	root, lock, err := openRootAndLock(dir, name+".lock")
	if err != nil {
		return nil, err
	}
	logName := name + ".fmp"
	created := false
	logFile, err := root.OpenFile(logName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		created = true
	} else if errors.Is(err, os.ErrExist) {
		logFile, err = openRegular(root, logName, os.O_RDWR)
	}
	if err != nil {
		lock.Close()
		root.Close()
		return nil, err
	}
	p := &PoolStore{
		root:     root,
		lock:     lock,
		log:      logFile,
		name:     name,
		maxBytes: maxBytes,
		index:    make(map[string]poolEntry),
	}
	if err := p.checkLeaseLocked(false); err != nil {
		p.Close()
		return nil, err
	}
	if created {
		if err := syncDir(root); err != nil {
			p.Close()
			return nil, err
		}
		return p, nil
	}
	if err := p.replay(); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// Limit returns the maximum total log file size in bytes.
func (p *PoolStore) Limit() int {
	return p.maxBytes
}

// Size returns the committed append-only log file size in bytes.
func (p *PoolStore) Size() (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.checkLeaseLocked(true); err != nil {
		return 0, err
	}
	return p.size, nil
}

// Members returns the sorted names of all members with at least one committed
// record in the pool log.
func (p *PoolStore) Members() ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.checkLeaseLocked(true); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(p.index))
	for member := range p.index {
		out = append(out, member)
	}
	slices.Sort(out)
	return out, nil
}

// Close releases the log file, directory handle, and exclusive lock. Lock and
// log files are never unlinked. Close is safe to call more than once.
func (p *PoolStore) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lock == nil {
		return nil
	}
	var logErr error
	if p.log != nil {
		logErr = p.log.Close()
	}
	err := errors.Join(logErr, p.root.Close(), p.lock.Close())
	p.log, p.root, p.lock = nil, nil, nil
	p.index = nil
	return err
}

func (p *PoolStore) checkLeaseLocked(checkSize bool) error {
	if err := checkLeaseFile(p.root, p.lock, p.name+".lock", p.uncertain); err != nil {
		return err
	}
	if p.log == nil {
		return os.ErrClosed
	}
	held, err := p.log.Stat()
	if err != nil {
		return err
	}
	current, err := p.root.Lstat(p.name + ".fmp")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && p.size > 0 {
			return ErrCorrupt
		}
		return err
	}
	if !private(held, false) || !private(current, false) || !os.SameFile(held, current) {
		return errors.New("pool mailbox log file replaced or not private")
	}
	if checkSize && held.Size() != p.size {
		return ErrCorrupt
	}
	return nil
}

func (p *PoolStore) digest(body []byte) []byte {
	h := sha256.New()
	h.Write([]byte("fari/mailbox/pool/1\x00" + p.name + "\x00"))
	h.Write(body)
	return h.Sum(nil)
}

func (p *PoolStore) encodeFrame(dst []byte, offset int64, member string, prev [sha256.Size]byte, data []byte) ([]byte, poolEntry) {
	frameLen := poolOverhead + len(member) + len(data)
	start := len(dst)
	dst = slices.Grow(dst, frameLen)
	frame := dst[start : start+frameLen]
	copy(frame[0:4], poolMagic)
	binary.BigEndian.PutUint16(frame[4:6], uint16(len(member)))
	binary.BigEndian.PutUint16(frame[6:8], 0)
	binary.BigEndian.PutUint32(frame[8:12], uint32(len(data)))
	copy(frame[12:poolHeader], prev[:])
	payloadStart := poolHeader + len(member)
	copy(frame[poolHeader:payloadStart], member)
	end := frameLen - sha256.Size
	copy(frame[payloadStart:end], data)
	sum := p.digest(frame[:end])
	copy(frame[end:], sum)
	var entry poolEntry
	entry.offset = offset
	entry.frameLen = frameLen
	entry.memberLen = len(member)
	entry.payloadLen = len(data)
	copy(entry.digest[:], sum)
	entry.head = hex.EncodeToString(sum)
	return dst[:start+frameLen], entry
}

func (p *PoolStore) truncateTail(offset int64) error {
	if err := p.log.Truncate(offset); err != nil {
		return err
	}
	if err := p.log.Sync(); err != nil {
		return err
	}
	p.size = offset
	return nil
}

func (p *PoolStore) replay() error {
	info, err := p.log.Stat()
	if err != nil {
		return err
	}
	fileSize := info.Size()
	if fileSize < 0 || fileSize > int64(p.maxBytes) {
		return fmt.Errorf("%w: pool log size %d exceeds limit %d", ErrCorrupt, fileSize, p.maxBytes)
	}
	var offset int64
	var hdr [poolHeader]byte
	for offset < fileSize {
		rem := fileSize - offset
		if rem < poolHeader {
			buf := hdr[:rem]
			if _, err := p.log.ReadAt(buf, offset); err != nil {
				return err
			}
			prefix := min(len(buf), len(poolMagic))
			if !bytes.HasPrefix([]byte(poolMagic), buf[:prefix]) {
				return ErrCorrupt
			}
			if rem >= 6 {
				memberLen := binary.BigEndian.Uint16(buf[4:6])
				if memberLen < 1 || memberLen > 64 {
					return ErrCorrupt
				}
			}
			if rem >= 8 && binary.BigEndian.Uint16(buf[6:8]) != 0 {
				return ErrCorrupt
			}
			if rem >= 12 {
				memberLen := int64(binary.BigEndian.Uint16(buf[4:6]))
				payloadLen := int64(binary.BigEndian.Uint32(buf[8:12]))
				if int64(poolOverhead)+memberLen+payloadLen > int64(p.maxBytes)-offset {
					return ErrCorrupt
				}
			}
			return p.truncateTail(offset)
		}
		if _, err := p.log.ReadAt(hdr[:], offset); err != nil {
			return err
		}
		if string(hdr[0:4]) != poolMagic {
			return ErrCorrupt
		}
		memberLen := int(binary.BigEndian.Uint16(hdr[4:6]))
		flags := binary.BigEndian.Uint16(hdr[6:8])
		payloadLen := uint64(binary.BigEndian.Uint32(hdr[8:12]))
		if memberLen < 1 || memberLen > 64 || flags != 0 {
			return ErrCorrupt
		}
		frameLen64 := uint64(poolOverhead) + uint64(memberLen) + payloadLen
		if frameLen64 > uint64(p.maxBytes)-uint64(offset) {
			return ErrCorrupt
		}
		frameLen := int64(frameLen64)
		if rem < frameLen {
			if rem >= int64(poolHeader+memberLen) {
				nameBuf := make([]byte, memberLen)
				if _, err := p.log.ReadAt(nameBuf, offset+poolHeader); err != nil {
					return err
				}
				member := string(nameBuf)
				if !validPoolMember(member) {
					return ErrCorrupt
				}
				var wantPrev [sha256.Size]byte
				if cur, ok := p.index[member]; ok {
					wantPrev = cur.digest
				}
				if !bytes.Equal(hdr[12:poolHeader], wantPrev[:]) {
					return ErrCorrupt
				}
			}
			return p.truncateTail(offset)
		}
		frame := make([]byte, frameLen)
		copy(frame[:poolHeader], hdr[:])
		if _, err := p.log.ReadAt(frame[poolHeader:], offset+poolHeader); err != nil {
			return err
		}
		payloadStart := poolHeader + memberLen
		member := string(frame[poolHeader:payloadStart])
		if !validPoolMember(member) {
			return ErrCorrupt
		}
		var wantPrev [sha256.Size]byte
		if cur, ok := p.index[member]; ok {
			wantPrev = cur.digest
		}
		if !bytes.Equal(frame[12:poolHeader], wantPrev[:]) {
			return ErrCorrupt
		}
		end := int(frameLen) - sha256.Size
		sum := p.digest(frame[:end])
		if !bytes.Equal(frame[end:], sum) {
			return ErrCorrupt
		}
		var entry poolEntry
		entry.offset = offset
		entry.frameLen = int(frameLen)
		entry.memberLen = memberLen
		entry.payloadLen = int(payloadLen)
		copy(entry.digest[:], sum)
		entry.head = hex.EncodeToString(sum)
		p.index[member] = entry
		offset += frameLen
	}
	p.size = offset
	return nil
}

// Load reads and verifies the latest committed record for member. Unseen
// members return (nil, "", nil). The caller owns the returned slice.
func (p *PoolStore) Load(member string) ([]byte, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.checkLeaseLocked(true); err != nil {
		return nil, "", err
	}
	if !validPoolMember(member) {
		return nil, "", errors.New("invalid pool member name")
	}
	entry, ok := p.index[member]
	if !ok {
		return nil, "", nil
	}
	frame := make([]byte, entry.frameLen)
	if _, err := p.log.ReadAt(frame, entry.offset); err != nil {
		return nil, "", ErrCorrupt
	}
	payloadStart := poolHeader + entry.memberLen
	end := entry.frameLen - sha256.Size
	if string(frame[0:4]) != poolMagic ||
		int(binary.BigEndian.Uint16(frame[4:6])) != entry.memberLen ||
		binary.BigEndian.Uint16(frame[6:8]) != 0 ||
		int(binary.BigEndian.Uint32(frame[8:12])) != entry.payloadLen ||
		string(frame[poolHeader:payloadStart]) != member {
		return nil, "", ErrCorrupt
	}
	sum := p.digest(frame[:end])
	if !bytes.Equal(frame[end:], sum) || !bytes.Equal(sum, entry.digest[:]) {
		return nil, "", ErrCorrupt
	}
	return frame[payloadStart:end:end], entry.head, nil
}

// Commit appends one verified record for member if its current head equals
// expected and the resulting log size stays within the pool cap. An uncertain
// write or sync fences this handle until closed and reopened.
func (p *PoolStore) Commit(member, expected string, data []byte) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.checkLeaseLocked(true); err != nil {
		return "", err
	}
	if !validPoolMember(member) {
		return "", errors.New("invalid pool member name")
	}
	frameLen := int64(poolOverhead) + int64(len(member)) + int64(len(data))
	if frameLen > int64(p.maxBytes) || p.size > int64(p.maxBytes)-frameLen {
		return "", fmt.Errorf("%w: pool mailbox limit is %d bytes", ErrFull, p.maxBytes)
	}
	cur := p.index[member]
	if cur.head != expected {
		return "", ErrStale
	}
	buf, entry := p.encodeFrame(nil, p.size, member, cur.digest, data)
	p.uncertain = true
	if _, err := p.log.WriteAt(buf, p.size); err != nil {
		return "", errors.Join(ErrUncertain, err)
	}
	if err := p.log.Sync(); err != nil {
		return "", errors.Join(ErrUncertain, err)
	}
	p.uncertain = false
	p.index[member] = entry
	p.size += frameLen
	return entry.head, nil
}

// CommitBatch validates every entry before writing and appends all distinct
// member records in one write and sync. If any entry is invalid, stale,
// duplicated, or would push the log past the pool cap, nothing is written.
func (p *PoolStore) CommitBatch(entries []PoolEntry) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.checkLeaseLocked(true); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(entries))
	var total int64
	for _, e := range entries {
		if !validPoolMember(e.Member) {
			return nil, errors.New("invalid pool member name")
		}
		if _, dup := seen[e.Member]; dup {
			return nil, errors.New("duplicate member in pool batch")
		}
		seen[e.Member] = struct{}{}
		frameLen := int64(poolOverhead) + int64(len(e.Member)) + int64(len(e.Data))
		if frameLen > int64(p.maxBytes) || total > int64(p.maxBytes)-frameLen || p.size > int64(p.maxBytes)-total-frameLen {
			return nil, fmt.Errorf("%w: pool mailbox limit is %d bytes", ErrFull, p.maxBytes)
		}
		if p.index[e.Member].head != e.Expected {
			return nil, ErrStale
		}
		total += frameLen
	}
	buf := make([]byte, 0, total)
	staged := make([]poolEntry, len(entries))
	heads := make([]string, len(entries))
	offset := p.size
	for i, e := range entries {
		var entry poolEntry
		buf, entry = p.encodeFrame(buf, offset, e.Member, p.index[e.Member].digest, e.Data)
		staged[i] = entry
		heads[i] = entry.head
		offset += int64(entry.frameLen)
	}
	p.uncertain = true
	if _, err := p.log.WriteAt(buf, p.size); err != nil {
		return nil, errors.Join(ErrUncertain, err)
	}
	if err := p.log.Sync(); err != nil {
		return nil, errors.Join(ErrUncertain, err)
	}
	p.uncertain = false
	for i, e := range entries {
		p.index[e.Member] = staged[i]
	}
	p.size += total
	return heads, nil
}

// PoolMember is a single-member view onto a shared PoolStore matching Store's
// Load, Commit, and Close methods. Closing a PoolMember only closes that view;
// callers still close the underlying PoolStore when finished.
type PoolMember struct {
	pool   *PoolStore
	member string
	closed atomic.Bool
}

// Member returns a single-member view backed by p without opening any files.
func (p *PoolStore) Member(member string) *PoolMember {
	return &PoolMember{pool: p, member: member}
}

func (m *PoolMember) Load() ([]byte, string, error) {
	if m.closed.Load() {
		return nil, "", os.ErrClosed
	}
	return m.pool.Load(m.member)
}

func (m *PoolMember) Commit(expected string, data []byte) (string, error) {
	if m.closed.Load() {
		return "", os.ErrClosed
	}
	return m.pool.Commit(m.member, expected, data)
}

func (m *PoolMember) Close() error {
	m.closed.Store(true)
	return nil
}
