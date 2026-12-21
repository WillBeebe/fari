package timeline

import (
	"bytes"
	"context"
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
	"time"
)

// Store owns a private, append-only log per seat. Each frame contains a
// complete, independently decodable block and a digest of the previous one.
type Store struct{ Dir, Seat string }
type Head struct {
	Events, Blocks, PayloadBytes, FileBytes uint64
	Last                                    uint64
	Digest                                  string
}

var seatName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

const (
	headerSize = 72
	maxFrame   = 256 << 10     // v0 (Fari 1): 256 KiB payload cap (MaxBlock = 4,096).
	maxFrameV1 = maxFrame * 16 // v1 (Fari 2): 4 MiB payload cap (MaxBlockV1 = 65,536).
)

func frameBounds(version string) (minSize, limitSize uint32, ok bool) {
	switch version {
	case "FTG1", "FTM1", "FTM2", "FTR1":
		return 32, maxFrame, true
	case "FTM3":
		return 4, maxFrameV1, true
	case "FTR2":
		return 32, maxFrameV1, true
	case "FTG2":
		return 36, maxFrameV1, true
	default:
		return 0, 0, false
	}
}

func (s Store) path() (string, error) {
	if s.Dir == "" || !seatName.MatchString(s.Seat) {
		return "", errors.New("supply -memory DIR and a lowercase -seat name")
	}
	return filepath.Join(s.Dir, s.Seat+".ftm"), nil
}

func (s Store) open(write bool) (*os.File, error) {
	return s.openContext(context.Background(), write)
}

func (s Store) openContext(ctx context.Context, write bool) (*os.File, error) {
	file, err := s.path()
	if err != nil {
		return nil, err
	}
	flag, lock := os.O_RDONLY, syscall.LOCK_SH
	if write {
		if err := os.MkdirAll(s.Dir, 0700); err != nil {
			return nil, err
		}
		flag, lock = os.O_RDWR|os.O_CREATE|os.O_APPEND, syscall.LOCK_EX
	}
	f, err := os.OpenFile(file, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0) {
		err = errors.New("expected a private regular timeline file")
	}
	if err == nil {
		err = lockContext(ctx, f, lock)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Blocking flock cannot be canceled. Try the lock directly and wait only
// on contention, keeping the descriptor and every retry on the caller.
func lockContext(ctx context.Context, f *os.File, lock int) error {
	if ctx.Done() == nil {
		return syscall.Flock(int(f.Fd()), lock)
	}
	var retry *time.Ticker
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := syscall.Flock(int(f.Fd()), lock|syscall.LOCK_NB)
		if err == syscall.EINTR {
			continue
		}
		if err != syscall.EWOULDBLOCK {
			return err
		}
		if retry == nil {
			retry = time.NewTicker(5 * time.Millisecond)
			defer retry.Stop()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-retry.C:
		}
	}
}

// Read validates the whole chain, visiting at most one block at a time.
// A visitor must discard its result if verification fails at any point.
func (s Store) Read(visit func([]Event) error) (Head, error) {
	f, err := s.open(false)
	if errors.Is(err, os.ErrNotExist) {
		return Head{}, nil
	}
	if err != nil {
		return Head{}, err
	}
	defer f.Close()
	if visit == nil {
		st, err := s.loadVerifiedState(context.Background(), f, true)
		if err != nil {
			return Head{}, err
		}
		return st.head, nil
	}
	return s.scan(f, visit)
}

func (s Store) identity() [32]byte { return sha256.Sum256([]byte("fari/timeline/1\x00" + s.Seat)) }

func (s Store) scan(f *os.File, visit func([]Event) error) (Head, error) {
	return s.walk(context.Background(), f, visit, nil)
}

// The selective path checks each frame digest and directory but never
// decodes an indexed payload here. The normal read path audits all rows.
func (s Store) walk(ctx context.Context, f *os.File, visit func([]Event) error, window *Window) (Head, error) {
	st, err := s.walkState(ctx, f, visit, window)
	if err != nil {
		return Head{}, err
	}
	return st.head, nil
}

func (s Store) walkState(ctx context.Context, f *os.File, visit func([]Event) error, window *Window) (*timelineState, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	var head Head
	var prev [32]byte
	owner := s.identity()
	var blocks []blockMeta
	fullAudited := true
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var h [headerSize]byte
		if _, err := io.ReadFull(f, h[:]); err != nil {
			if err == io.EOF {
				if window != nil {
					if err := window.finalize(); err != nil {
						return nil, err
					}
				}
				st := &timelineState{
					owner:       owner,
					head:        head,
					lastSum:     prev,
					fullAudited: fullAudited,
					blocks:      blocks,
				}
				if statErr == nil {
					if stamp, ok := fileStampOf(info); ok && uint64(stamp.size) == head.FileBytes {
						st.stamp = stamp
						if path, err := s.path(); err == nil {
							tlCachePut(path, st)
							if head.FileBytes >= 32<<10 {
								s.saveIndexFile(path, st)
							}
						}
					}
				}
				return st, nil
			}
			return nil, fmt.Errorf("incomplete block header at byte %d: %w", head.FileBytes, err)
		}
		size := binary.BigEndian.Uint32(h[4:8])
		version := string(h[:4])
		minSize, limitSize, ok := frameBounds(version)
		if !ok || size > limitSize || size < minSize || !bytes.Equal(h[8:40], owner[:]) || !bytes.Equal(h[40:], prev[:]) {
			return nil, fmt.Errorf("invalid block or chain at byte %d", head.FileBytes)
		}
		frame := make([]byte, headerSize+int(size)+32)
		copy(frame, h[:])
		if _, err := io.ReadFull(f, frame[headerSize:]); err != nil {
			return nil, fmt.Errorf("incomplete block at byte %d: %w", head.FileBytes, err)
		}
		sum := sha256.Sum256(frame[:len(frame)-32])
		if !bytes.Equal(sum[:], frame[len(frame)-32:]) {
			return nil, fmt.Errorf("block digest mismatch at byte %d", head.FileBytes)
		}
		blockOffset := head.FileBytes
		var events []Event
		var err error
		payload := frame[headerSize : len(frame)-32]
		switch version {
		case "FTG1", "FTG2":
			wantV2 := version == "FTG2"
			maxRows := MaxBlock
			if wantV2 {
				maxRows = MaxBlockV1
			}
			first, last := binary.LittleEndian.Uint64(payload), binary.LittleEndian.Uint64(payload[8:])
			index, e := OpenIndex(payload[16:])
			if e != nil || index.v2 != wantV2 || index.Len() > maxRows {
				return nil, errIndex
			}
			if index.Len() == 0 {
				if first != 0 || last != 0 {
					return nil, errIndex
				}
				blocks = append(blocks, newBlockMeta(blockOffset, len(frame), version, 0, 0, 0, sum))
				prev = sum
				head.advanceCount(0, head.Last, len(frame), sum)
				if visit != nil {
					if err := visit([]Event{}); err != nil {
						return nil, err
					}
				}
				continue
			}
			if first < head.Last || last < first || last > 1<<63-1 {
				return nil, errIndex
			}
			if window != nil {
				fullAudited = false
				window.push(index)
				blocks = append(blocks, newBlockMeta(blockOffset, len(frame), version, index.Len(), first, last, sum))
				prev = sum
				head.advanceCount(index.Len(), last, len(frame), sum)
				continue
			}
			events, _, err = index.Range(0, index.Len())
			if err == nil {
				if events[0].Time != first || events[len(events)-1].Time != last {
					return nil, errIndex
				}
				for i := 1; i < len(events); i++ {
					if events[i].Time < events[i-1].Time {
						return nil, errEvent
					}
				}
				for i := 0; i < index.Len(); i++ {
					fp, row := index.entry(i)
					if fp != fingerprint(events[row].Observation) {
						return nil, errIndex
					}
				}
			}
		case "FTM1":
			events, err = Decode(payload)
		case "FTM2":
			events, err = DecodeV2(payload)
		case "FTM3":
			events, err = DecodeV3(payload)
		case "FTR1", "FTR2":
			maxRows, sizeErr := MaxBlock, errSize
			if version == "FTR2" {
				maxRows, sizeErr = MaxBlockV1, errSizeV1
			}
			if len(payload) > 32*maxRows {
				return nil, sizeErr
			}
			events, err = ParseRaw(payload)
			for i := 1; i < len(events); i++ {
				if events[i].Time < events[i-1].Time {
					return nil, errEvent
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if len(events) == 0 {
			blocks = append(blocks, newBlockMeta(blockOffset, len(frame), version, 0, 0, 0, sum))
			prev = sum
			head.advanceCount(0, head.Last, len(frame), sum)
			if visit != nil {
				if err := visit(events); err != nil {
					return nil, err
				}
			}
			continue
		}
		if events[0].Time < head.Last {
			return nil, errors.New("time moved backwards between blocks")
		}
		if window != nil {
			// Legacy frames have no directory. Account for the full decoding
			// work required to adapt them before serving a selective query.
			if err := window.legacy(events); err != nil {
				return nil, err
			}
		}
		blocks = append(blocks, newBlockMeta(blockOffset, len(frame), version, len(events), events[0].Time, events[len(events)-1].Time, sum))
		prev = sum
		head.advance(events, len(frame), sum)
		if visit != nil {
			if err := visit(events); err != nil {
				return nil, err
			}
		}

	}
}

func (h *Head) advance(events []Event, size int, sum [32]byte) {
	if len(events) == 0 {
		h.advanceCount(0, h.Last, size, sum)
		return
	}
	h.advanceCount(len(events), events[len(events)-1].Time, size, sum)
}

func (h *Head) advanceCount(n int, last uint64, size int, sum [32]byte) {
	h.Last = last
	h.Blocks++
	h.Events += uint64(n)
	h.FileBytes += uint64(size)
	h.PayloadBytes += uint64(size - headerSize - 32)
	h.Digest = hex.EncodeToString(sum[:])
}

// Append rejects stale writers. An incomplete last block is never ignored
// or automatically rewritten. Keep the original journal for reconstruction.
func (s Store) Append(expected string, events []Event) (Head, error) {
	return s.append(expected, events, false)
}

// AppendV1 commits a Fari 2 block of 0..MaxBlockV1 events using FTM3 (EncodeV3)
// or FTR2 raw fallback when raw is no larger.
func (s Store) AppendV1(expected string, events []Event) (Head, error) {
	return s.append(expected, events, true)
}

func (s Store) append(expected string, events []Event, v1 bool) (Head, error) {
	version, blob, err := encodeOrRaw(events, v1)
	if err != nil {
		return Head{}, err
	}
	f, err := s.open(true)
	if err != nil {
		return Head{}, err
	}
	defer f.Close()
	st, err := s.loadVerifiedState(context.Background(), f, false)
	if err != nil {
		return Head{}, err
	}
	if st.head.Digest != expected {
		return Head{}, errors.New("timeline advanced since recall")
	}
	if len(events) > 0 && events[0].Time < st.head.Last {
		return Head{}, errors.New("time moved backwards")
	}
	return s.writeFrameWithState(f, st, events, version, blob)
}

func (s Store) write(f *os.File, head Head, events []Event, blob []byte, v1 bool) (Head, error) {
	if len(events) > 0 && events[0].Time < head.Last {
		return Head{}, errors.New("time moved backwards")
	}
	version, rawVersion := "FTM2", "FTR1"
	if v1 {
		version, rawVersion = "FTM3", "FTR2"
	}
	if len(events) > 0 && len(blob) >= 32*len(events) {
		version = rawVersion
		blob = Raw(events)
	}
	return s.writeFrame(f, head, events, version, blob)
}

func (s Store) writeFrame(f *os.File, head Head, events []Event, version string, blob []byte) (Head, error) {
	if path, err := s.path(); err == nil {
		tlCacheDelete(path)
		_ = os.Remove(indexPath(path))
	}
	nextHead, _, err := s.writeFrameRaw(f, head, events, version, blob)
	return nextHead, err
}

func (s Store) writeFrameWithState(f *os.File, st *timelineState, events []Event, version string, blob []byte) (Head, error) {
	return s.writeFrameWithStateOpts(f, st, events, version, blob, true)
}

func (s Store) writeFrameWithStateOpts(f *os.File, st *timelineState, events []Event, version string, blob []byte, persistIdx bool) (Head, error) {
	offset := st.head.FileBytes
	nextHead, sum, err := s.writeFrameRaw(f, st.head, events, version, blob)
	if err != nil {
		return Head{}, err
	}
	frameLen := int(nextHead.FileBytes - offset)
	var firstTime, lastTime uint64
	if len(events) > 0 {
		firstTime = events[0].Time
		lastTime = events[len(events)-1].Time
	}
	blocks := make([]blockMeta, len(st.blocks)+1)
	copy(blocks, st.blocks)
	blocks[len(st.blocks)] = newBlockMeta(offset, frameLen, version, len(events), firstTime, lastTime, sum)
	nextState := &timelineState{
		owner:       st.owner,
		head:        nextHead,
		lastSum:     sum,
		fullAudited: st.fullAudited,
		blocks:      blocks,
	}
	if info, err := f.Stat(); err == nil {
		if stamp, ok := fileStampOf(info); ok && uint64(stamp.size) == nextHead.FileBytes {
			nextState.stamp = stamp
			if path, err := s.path(); err == nil {
				tlCachePut(path, nextState)
				if persistIdx && nextHead.FileBytes >= 32<<10 {
					s.saveIndexFile(path, nextState)
				}
			}
		}
	}
	return nextHead, nil
}

func (s Store) writeFrameRaw(f *os.File, head Head, events []Event, version string, blob []byte) (Head, [32]byte, error) {
	minSize, limitSize, ok := frameBounds(version)
	if !ok || uint64(len(blob)) < uint64(minSize) || uint64(len(blob)) > uint64(limitSize) {
		if version == "FTM3" || version == "FTR2" || version == "FTG2" {
			return Head{}, [32]byte{}, errSizeV1
		}
		return Head{}, [32]byte{}, errSize
	}
	frame := make([]byte, headerSize+len(blob), headerSize+len(blob)+32)
	copy(frame, version)
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(blob)))
	owner := s.identity()
	copy(frame[8:], owner[:])
	prev, _ := hex.DecodeString(head.Digest)
	copy(frame[40:], prev)
	copy(frame[headerSize:], blob)
	sum := sha256.Sum256(frame)
	frame = append(frame, sum[:]...)
	if _, err := f.Write(frame); err != nil {
		return Head{}, [32]byte{}, err
	}
	if err := f.Sync(); err != nil {
		return Head{}, [32]byte{}, err
	}
	if head.Blocks == 0 {
		dir, err := os.Open(s.Dir)
		if err != nil {
			return Head{}, [32]byte{}, err
		}
		defer dir.Close()
		if err := dir.Sync(); err != nil {
			return Head{}, [32]byte{}, err
		}
	}
	head.advance(events, len(frame), sum)
	return head, sum, nil
}

// Sync consumes a complete canonical replay. It checks the existing prefix
// byte-for-byte, then appends only missing blocks. Interrupted replays resume.
func (s Store) Sync(r io.Reader) (Head, error) { return s.sync(r, false) }

// SyncV1 behaves like Sync, appending missing blocks of up to MaxBlockV1 events
// as FTM3/FTR2 frames.
func (s Store) SyncV1(r io.Reader) (Head, error) { return s.sync(r, true) }

func (s Store) sync(r io.Reader, v1 bool) (Head, error) {
	f, err := s.open(true)
	if err != nil {
		return Head{}, err
	}
	defer f.Close()
	st, err := s.walkState(context.Background(), f, func(block []Event) error {
		raw := Raw(block)
		prior := make([]byte, len(raw))
		if _, err := io.ReadFull(r, prior); err != nil || !bytes.Equal(prior, raw) {
			return errors.New("timeline diverges from journal")
		}
		return nil
	}, nil)
	if err != nil {
		return Head{}, err
	}
	limit := MaxBlock
	if v1 {
		limit = MaxBlockV1
	}
	buf := make([]byte, 32*limit)
	path, _ := s.path()
	for {
		n, e := io.ReadFull(r, buf)
		if e == io.EOF {
			return st.head, nil
		}
		if e != nil && e != io.ErrUnexpectedEOF {
			return Head{}, e
		}
		events, err := ParseRaw(buf[:n])
		if err != nil {
			return Head{}, err
		}
		version, blob, err := encodeOrRaw(events, v1)
		if err != nil {
			return Head{}, err
		}
		if len(events) > 0 && events[0].Time < st.head.Last {
			return Head{}, errors.New("time moved backwards")
		}
		nextHead, err := s.writeFrameWithState(f, st, events, version, blob)
		if err != nil {
			return Head{}, err
		}
		if updated, ok := tlCacheGet(path); ok {
			st = updated
		} else {
			st = &timelineState{owner: st.owner, head: nextHead, fullAudited: st.fullAudited}
		}
	}
}

type fileStamp struct {
	dev       uint64
	ino       uint64
	size      int64
	mtimeSec  int64
	mtimeNsec int64
	ctimeSec  int64
	ctimeNsec int64
}

type blockMeta struct {
	offset     uint64
	frameBytes uint64
	version    [4]byte
	events     uint32
	firstTime  uint64
	lastTime   uint64
	sum        [32]byte
}

type timelineState struct {
	owner       [32]byte
	stamp       fileStamp
	head        Head
	lastSum     [32]byte
	fullAudited bool
	blocks      []blockMeta
}

func newBlockMeta(offset uint64, frameBytes int, version string, events int, first, last uint64, sum [32]byte) blockMeta {
	var ver [4]byte
	copy(ver[:], version)
	return blockMeta{
		offset:     offset,
		frameBytes: uint64(frameBytes),
		version:    ver,
		events:     uint32(events),
		firstTime:  first,
		lastTime:   last,
		sum:        sum,
	}
}

func fileStampOf(info os.FileInfo) (fileStamp, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileStamp{}, false
	}
	mtime := info.ModTime()
	ctimeSec, ctimeNsec := changeTime(st)
	return fileStamp{
		dev:       uint64(st.Dev),
		ino:       uint64(st.Ino),
		size:      info.Size(),
		mtimeSec:  mtime.Unix(),
		mtimeNsec: int64(mtime.Nanosecond()),
		ctimeSec:  ctimeSec,
		ctimeNsec: ctimeNsec,
	}, true
}

const maxTimelineCacheEntries = 256

var tlCache struct {
	mu      sync.Mutex
	entries map[string]*timelineState
	order   []string
}

func tlCacheGet(path string) (*timelineState, bool) {
	if path == "" {
		return nil, false
	}
	key := filepath.Clean(path)
	tlCache.mu.Lock()
	defer tlCache.mu.Unlock()
	if tlCache.entries == nil {
		return nil, false
	}
	st, ok := tlCache.entries[key]
	return st, ok
}

func tlCachePut(path string, st *timelineState) {
	if path == "" || st == nil {
		return
	}
	key := filepath.Clean(path)
	tlCache.mu.Lock()
	defer tlCache.mu.Unlock()
	if tlCache.entries == nil {
		tlCache.entries = make(map[string]*timelineState, 32)
	}
	if _, exists := tlCache.entries[key]; !exists {
		if len(tlCache.order) >= maxTimelineCacheEntries {
			evict := tlCache.order[0]
			tlCache.order = tlCache.order[1:]
			delete(tlCache.entries, evict)
		}
		tlCache.order = append(tlCache.order, key)
	}
	tlCache.entries[key] = st
}

func tlCacheDelete(path string) {
	if path == "" {
		return
	}
	key := filepath.Clean(path)
	tlCache.mu.Lock()
	defer tlCache.mu.Unlock()
	delete(tlCache.entries, key)
}

func indexPath(ftmPath string) string {
	return ftmPath + ".idx"
}

const (
	indexMagic      = "FTI1"
	indexHeaderSize = 4 + 32 + 56 + 1 + 40 + 32 + 4
	indexBlockSize  = 8 + 8 + 4 + 4 + 8 + 8 + 32
)

func (s Store) tryLoadCachedState(f *os.File, requireFullAudit bool) (*timelineState, bool) {
	path, err := s.path()
	if err != nil {
		return nil, false
	}
	info, err := f.Stat()
	if err != nil {
		return nil, false
	}
	stamp, ok := fileStampOf(info)
	if !ok {
		return nil, false
	}
	owner := s.identity()
	if stamp.size == 0 {
		return &timelineState{owner: owner, stamp: stamp, fullAudited: true}, true
	}
	if st, ok := tlCacheGet(path); ok {
		if st.owner == owner && st.stamp == stamp && uint64(stamp.size) == st.head.FileBytes && (!requireFullAudit || st.fullAudited) {
			return st, true
		}
	}
	if st, ok := s.loadIndexFile(path, owner, stamp, requireFullAudit); ok {
		tlCachePut(path, st)
		return st, true
	}
	return nil, false
}

func (s Store) loadVerifiedState(ctx context.Context, f *os.File, requireFullAudit bool) (*timelineState, error) {
	if st, ok := s.tryLoadCachedState(f, requireFullAudit); ok {
		return st, nil
	}
	var w *Window
	if !requireFullAudit {
		w = &Window{}
	}
	return s.walkState(ctx, f, nil, w)
}

func (s Store) saveIndexFile(ftmPath string, st *timelineState) {
	if st == nil || st.stamp.size == 0 {
		return
	}
	total := indexHeaderSize + len(st.blocks)*indexBlockSize + 32
	buf := make([]byte, indexHeaderSize+len(st.blocks)*indexBlockSize, total)
	copy(buf[:4], indexMagic)
	copy(buf[4:36], st.owner[:])
	le := binary.LittleEndian
	off := 36
	le.PutUint64(buf[off:], st.stamp.dev)
	le.PutUint64(buf[off+8:], st.stamp.ino)
	le.PutUint64(buf[off+16:], uint64(st.stamp.size))
	le.PutUint64(buf[off+24:], uint64(st.stamp.mtimeSec))
	le.PutUint64(buf[off+32:], uint64(st.stamp.mtimeNsec))
	le.PutUint64(buf[off+40:], uint64(st.stamp.ctimeSec))
	le.PutUint64(buf[off+48:], uint64(st.stamp.ctimeNsec))
	off += 56
	if st.fullAudited {
		buf[off] = 1
	}
	off++
	le.PutUint64(buf[off:], st.head.Events)
	le.PutUint64(buf[off+8:], st.head.Blocks)
	le.PutUint64(buf[off+16:], st.head.PayloadBytes)
	le.PutUint64(buf[off+24:], st.head.FileBytes)
	le.PutUint64(buf[off+32:], st.head.Last)
	off += 40
	copy(buf[off:], st.lastSum[:])
	off += 32
	le.PutUint32(buf[off:], uint32(len(st.blocks)))
	off += 4
	for _, b := range st.blocks {
		le.PutUint64(buf[off:], b.offset)
		le.PutUint64(buf[off+8:], b.frameBytes)
		copy(buf[off+16:off+20], b.version[:])
		le.PutUint32(buf[off+20:], b.events)
		le.PutUint64(buf[off+24:], b.firstTime)
		le.PutUint64(buf[off+32:], b.lastTime)
		copy(buf[off+40:off+72], b.sum[:])
		off += indexBlockSize
	}
	sum := sha256.Sum256(buf)
	buf = append(buf, sum[:]...)
	idxFile := indexPath(ftmPath)
	tf, err := os.CreateTemp(filepath.Dir(idxFile), "."+filepath.Base(idxFile)+".*")
	if err != nil {
		return
	}
	tmpName := tf.Name()
	if _, err := tf.Write(buf); err != nil {
		tf.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tf.Chmod(0600); err != nil {
		tf.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, idxFile); err != nil {
		_ = os.Remove(tmpName)
	}
}

func (s Store) loadIndexFile(ftmPath string, owner [32]byte, stamp fileStamp, requireFullAudit bool) (*timelineState, bool) {
	f, err := os.OpenFile(indexPath(ftmPath), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, false
	}
	if info.Size() < indexHeaderSize+32 || info.Size() > 64<<20 {
		return nil, false
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, false
	}
	body := data[:len(data)-32]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], data[len(data)-32:]) {
		return nil, false
	}
	if string(body[:4]) != indexMagic || !bytes.Equal(body[4:36], owner[:]) {
		return nil, false
	}
	le := binary.LittleEndian
	off := 36
	gotStamp := fileStamp{
		dev:       le.Uint64(body[off:]),
		ino:       le.Uint64(body[off+8:]),
		size:      int64(le.Uint64(body[off+16:])),
		mtimeSec:  int64(le.Uint64(body[off+24:])),
		mtimeNsec: int64(le.Uint64(body[off+32:])),
		ctimeSec:  int64(le.Uint64(body[off+40:])),
		ctimeNsec: int64(le.Uint64(body[off+48:])),
	}
	if gotStamp != stamp {
		return nil, false
	}
	off += 56
	fullAudited := body[off] == 1
	if requireFullAudit && !fullAudited {
		return nil, false
	}
	off++
	head := Head{
		Events:       le.Uint64(body[off:]),
		Blocks:       le.Uint64(body[off+8:]),
		PayloadBytes: le.Uint64(body[off+16:]),
		FileBytes:    le.Uint64(body[off+24:]),
		Last:         le.Uint64(body[off+32:]),
	}
	if head.FileBytes != uint64(stamp.size) {
		return nil, false
	}
	off += 40
	var lastSum [32]byte
	copy(lastSum[:], body[off:off+32])
	head.Digest = hex.EncodeToString(lastSum[:])
	off += 32
	n := int(le.Uint32(body[off:]))
	off += 4
	if uint64(n) != head.Blocks || len(body) != indexHeaderSize+n*indexBlockSize {
		return nil, false
	}
	blocks := make([]blockMeta, n)
	for i := range blocks {
		b := &blocks[i]
		b.offset = le.Uint64(body[off:])
		b.frameBytes = le.Uint64(body[off+8:])
		copy(b.version[:], body[off+16:off+20])
		b.events = le.Uint32(body[off+20:])
		b.firstTime = le.Uint64(body[off+24:])
		b.lastTime = le.Uint64(body[off+32:])
		copy(b.sum[:], body[off+40:off+72])
		off += indexBlockSize
	}
	return &timelineState{
		owner:       owner,
		stamp:       stamp,
		head:        head,
		lastSum:     lastSum,
		fullAudited: fullAudited,
		blocks:      blocks,
	}, true
}

func (s Store) populateWindowFromState(ctx context.Context, f *os.File, st *timelineState, w *Window) error {
	start := len(st.blocks)
	rows := 0
	for start > 0 && rows < w.keep {
		start--
		rows += int(st.blocks[start].events)
	}
	for _, b := range st.blocks[start:] {
		if err := ctx.Err(); err != nil {
			*w = Window{keep: w.keep}
			return err
		}
		if b.frameBytes < headerSize+32 || b.frameBytes > maxFrameV1+headerSize+32 {
			*w = Window{keep: w.keep}
			return errBlock
		}
		frame := make([]byte, b.frameBytes)
		if _, err := io.ReadFull(io.NewSectionReader(f, int64(b.offset), int64(b.frameBytes)), frame); err != nil {
			*w = Window{keep: w.keep}
			return err
		}
		sum := sha256.Sum256(frame[:len(frame)-32])
		if sum != b.sum || !bytes.Equal(sum[:], frame[len(frame)-32:]) {
			*w = Window{keep: w.keep}
			return errBlock
		}
		version := string(b.version[:])
		payload := frame[headerSize : len(frame)-32]
		switch version {
		case "FTG1", "FTG2":
			index, err := OpenIndex(payload[16:])
			if err != nil {
				*w = Window{keep: w.keep}
				return err
			}
			w.push(index)
		case "FTM1":
			events, err := Decode(payload)
			if err != nil {
				*w = Window{keep: w.keep}
				return err
			}
			if err := w.legacy(events); err != nil {
				*w = Window{keep: w.keep}
				return err
			}
		case "FTM2":
			events, err := DecodeV2(payload)
			if err != nil {
				*w = Window{keep: w.keep}
				return err
			}
			if err := w.legacy(events); err != nil {
				*w = Window{keep: w.keep}
				return err
			}
		case "FTM3":
			events, err := DecodeV3(payload)
			if err != nil {
				*w = Window{keep: w.keep}
				return err
			}
			if err := w.legacy(events); err != nil {
				*w = Window{keep: w.keep}
				return err
			}
		case "FTR1", "FTR2":
			events, err := ParseRaw(payload)
			if err != nil {
				*w = Window{keep: w.keep}
				return err
			}
			if err := w.legacy(events); err != nil {
				*w = Window{keep: w.keep}
				return err
			}
		default:
			*w = Window{keep: w.keep}
			return errBlock
		}
	}
	if err := w.finalize(); err != nil {
		*w = Window{keep: w.keep}
		return err
	}
	w.Head = st.head
	return nil
}
