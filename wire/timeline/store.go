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
	return s.scan(f, visit)
}

func (s Store) identity() [32]byte { return sha256.Sum256([]byte("fari/timeline/1\x00" + s.Seat)) }

func (s Store) scan(f *os.File, visit func([]Event) error) (Head, error) {
	return s.walk(context.Background(), f, visit, nil)
}

// The selective path checks each frame digest and directory but never
// decodes an indexed payload here. The normal read path audits all rows.
func (s Store) walk(ctx context.Context, f *os.File, visit func([]Event) error, window *Window) (Head, error) {
	var head Head
	var prev [32]byte
	owner := s.identity()
	for {
		if err := ctx.Err(); err != nil {
			return Head{}, err
		}
		var h [headerSize]byte
		if _, err := io.ReadFull(f, h[:]); err != nil {
			if err == io.EOF {
				return head, nil
			}
			return Head{}, fmt.Errorf("incomplete block header at byte %d: %w", head.FileBytes, err)
		}
		size := binary.BigEndian.Uint32(h[4:8])
		version := string(h[:4])
		minSize, limitSize, ok := frameBounds(version)
		if !ok || size > limitSize || size < minSize || !bytes.Equal(h[8:40], owner[:]) || !bytes.Equal(h[40:], prev[:]) {
			return Head{}, fmt.Errorf("invalid block or chain at byte %d", head.FileBytes)
		}
		frame := make([]byte, headerSize+int(size)+32)
		copy(frame, h[:])
		if _, err := io.ReadFull(f, frame[headerSize:]); err != nil {
			return Head{}, fmt.Errorf("incomplete block at byte %d: %w", head.FileBytes, err)
		}
		sum := sha256.Sum256(frame[:len(frame)-32])
		if !bytes.Equal(sum[:], frame[len(frame)-32:]) {
			return Head{}, fmt.Errorf("block digest mismatch at byte %d", head.FileBytes)
		}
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
				return Head{}, errIndex
			}
			if index.Len() == 0 {
				if first != 0 || last != 0 {
					return Head{}, errIndex
				}
				prev = sum
				head.advanceCount(0, head.Last, len(frame), sum)
				if visit != nil {
					if err := visit([]Event{}); err != nil {
						return Head{}, err
					}
				}
				continue
			}
			if first < head.Last || last < first || last > 1<<63-1 {
				return Head{}, errIndex
			}
			if window != nil {
				window.push(index)
				prev = sum
				head.advanceCount(index.Len(), last, len(frame), sum)
				continue
			}
			events, _, err = index.Range(0, index.Len())
			if err == nil {
				if events[0].Time != first || events[len(events)-1].Time != last {
					return Head{}, errIndex
				}
				for i := 1; i < len(events); i++ {
					if events[i].Time < events[i-1].Time {
						return Head{}, errEvent
					}
				}
				for i := 0; i < index.Len(); i++ {
					fp, row := index.entry(i)
					if fp != fingerprint(events[row].Observation) {
						return Head{}, errIndex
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
				return Head{}, sizeErr
			}
			events, err = ParseRaw(payload)
			for i := 1; i < len(events); i++ {
				if events[i].Time < events[i-1].Time {
					return Head{}, errEvent
				}
			}
		}
		if err != nil {
			return Head{}, err
		}
		if len(events) == 0 {
			prev = sum
			head.advanceCount(0, head.Last, len(frame), sum)
			if visit != nil {
				if err := visit(events); err != nil {
					return Head{}, err
				}
			}
			continue
		}
		if events[0].Time < head.Last {
			return Head{}, errors.New("time moved backwards between blocks")
		}
		if window != nil {
			// Legacy frames have no directory. Account for the full decoding
			// work required to adapt them before serving a selective query.
			if err := window.legacy(events); err != nil {
				return Head{}, err
			}
		}
		prev = sum
		head.advance(events, len(frame), sum)
		if visit != nil {
			if err := visit(events); err != nil {
				return Head{}, err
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
	blob, err := encode(events, true, v1)
	if err != nil {
		return Head{}, err
	}
	f, err := s.open(true)
	if err != nil {
		return Head{}, err
	}
	defer f.Close()
	head, err := s.scan(f, nil)
	if err != nil {
		return Head{}, err
	}
	if head.Digest != expected {
		return Head{}, errors.New("timeline advanced since recall")
	}
	return s.write(f, head, events, blob, v1)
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
	minSize, limitSize, ok := frameBounds(version)
	if !ok || uint64(len(blob)) < uint64(minSize) || uint64(len(blob)) > uint64(limitSize) {
		if version == "FTM3" || version == "FTR2" || version == "FTG2" {
			return Head{}, errSizeV1
		}
		return Head{}, errSize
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
		return Head{}, err
	}
	if err := f.Sync(); err != nil {
		return Head{}, err
	}
	if head.Blocks == 0 {
		dir, err := os.Open(s.Dir)
		if err != nil {
			return Head{}, err
		}
		defer dir.Close()
		if err := dir.Sync(); err != nil {
			return Head{}, err
		}
	}
	head.advance(events, len(frame), sum)
	return head, nil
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
	head, err := s.scan(f, func(block []Event) error {
		raw := Raw(block)
		prior := make([]byte, len(raw))
		if _, err := io.ReadFull(r, prior); err != nil || !bytes.Equal(prior, raw) {
			return errors.New("timeline diverges from journal")
		}
		return nil
	})
	if err != nil {
		return Head{}, err
	}
	limit := MaxBlock
	if v1 {
		limit = MaxBlockV1
	}
	buf := make([]byte, 32*limit)
	for {
		n, e := io.ReadFull(r, buf)
		if e == io.EOF {
			return head, nil
		}
		if e != nil && e != io.ErrUnexpectedEOF {
			return Head{}, e
		}
		events, err := ParseRaw(buf[:n])
		if err != nil {
			return Head{}, err
		}
		blob, err := encode(events, true, v1)
		if err != nil {
			return Head{}, err
		}
		head, err = s.write(f, head, events, blob, v1)
		if err != nil {
			return Head{}, err
		}
	}
}
