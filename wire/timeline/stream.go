package timeline

import (
	"context"
	"errors"
	"fmt"
	"io"
)

var errBatchV1 = fmt.Errorf("expected 1 to %d events", MaxBlockV1)

// Stream verifies the existing chain once and holds the exclusive seat lock
// through EOF. The first acknowledgement is the verified starting head.
// Each later acknowledgement follows a durable commit of exactly batch events.
// If delivery of an acknowledgement fails, inspect the head before retrying.
// Callbacks must not re-enter the same store while its lock is held.
func (s Store) Stream(expected string, batch int, r io.Reader, ack func(Head) error) error {
	return s.stream(expected, batch, r, ack, false)
}

// StreamV1 behaves like Stream, accepting batch sizes of 1..MaxBlockV1 and
// committing FTM3/FTR2 frames.
func (s Store) StreamV1(expected string, batch int, r io.Reader, ack func(Head) error) error {
	return s.stream(expected, batch, r, ack, true)
}

func (s Store) stream(expected string, batch int, r io.Reader, ack func(Head) error, v1 bool) error {
	limit := MaxBlock
	if v1 {
		limit = MaxBlockV1
	}
	if batch < 1 || batch > limit {
		if v1 {
			return errBatchV1
		}
		return errSize
	}
	if r == nil || ack == nil {
		return errors.New("stream requires an input and an acknowledgement callback")
	}
	f, err := s.open(true)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := s.loadVerifiedState(context.Background(), f, false)
	if err != nil {
		return err
	}
	if st.head.Digest != expected {
		return errors.New("timeline advanced since recall")
	}
	if err := ack(st.head); err != nil {
		return err
	}
	path, _ := s.path()
	defer func() {
		if st != nil && path != "" && st.head.FileBytes >= 32<<10 {
			s.saveIndexFile(path, st)
		}
	}()
	buf := make([]byte, 32*batch)
	for {
		if _, err := io.ReadFull(r, buf); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		rows, err := ParseRaw(buf)
		if err != nil {
			return err
		}
		version, encoded, err := encodeOrRaw(rows, v1)
		if err != nil {
			return err
		}
		if len(rows) > 0 && rows[0].Time < st.head.Last {
			return errors.New("time moved backwards")
		}
		nextHead, err := s.writeFrameWithStateOpts(f, st, rows, version, encoded, false)
		if err != nil {
			return err
		}
		if updated, ok := tlCacheGet(path); ok {
			st = updated
		} else {
			st = &timelineState{owner: st.owner, head: nextHead, fullAudited: st.fullAudited}
		}
		if err := ack(nextHead); err != nil {
			return err
		}
	}
}
