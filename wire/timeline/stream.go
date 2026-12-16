package timeline

import (
	"errors"
	"io"
)

// Stream verifies the existing chain once and holds the exclusive seat lock
// through EOF. The first acknowledgement is the verified starting head.
// Each later acknowledgement follows a durable commit of exactly batch events.
// If delivery of an acknowledgement fails, inspect the head before retrying.
// Callbacks must not re-enter the same store while its lock is held.
func (s Store) Stream(expected string, batch int, r io.Reader, ack func(Head) error) error {
	if batch < 1 || batch > MaxBlock {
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
	head, err := s.scan(f, nil)
	if err != nil {
		return err
	}
	if head.Digest != expected {
		return errors.New("timeline advanced since recall")
	}
	if err := ack(head); err != nil {
		return err
	}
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
		encoded, err := EncodeV2(rows)
		if err != nil {
			return err
		}
		head, err = s.write(f, head, rows, encoded)
		if err != nil {
			return err
		}
		if err := ack(head); err != nil {
			return err
		}
	}
}
