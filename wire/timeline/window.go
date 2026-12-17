package timeline

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
)

// Window owns a bounded suffix of immutable compressed frames. The oldest
// frame may overlap the cutoff. No query may reveal expired rows.
// Use one reader per window. All queries share one decoded page. Decoded
// counts only rows actually decompressed or adapted from legacy frames.
type Window struct {
	Head       Head
	Decoded    int
	frames     []*Index
	cache      pageCache
	keep, rows int
}

func (w *Window) push(x *Index) {
	if w.keep == 0 || x.Len() == 0 {
		return
	}
	w.frames = append(w.frames, x)
	w.rows += x.Len()
	for w.rows-w.frames[0].Len() >= w.keep {
		w.rows -= w.frames[0].Len()
		w.frames[0] = nil
		w.frames = w.frames[1:]
	}
}
func (w *Window) legacy(events []Event) error {
	w.Decoded += len(events)
	if w.keep == 0 {
		return nil
	}
	data, err := Pack(events, 32)
	if err != nil {
		return err
	}
	x, err := OpenIndex(data)
	if err != nil {
		return err
	}
	w.push(x)
	return nil
}

func (s Store) Window(retain int) (*Window, error) {
	return s.WindowContext(context.Background(), retain)
}

// WindowContext builds a retained snapshot. Cancellation interrupts a wait
// for a writer's lock and is checked between frames. It never exposes a
// partial window or binds a completed snapshot to the caller's context.
func (s Store) WindowContext(ctx context.Context, retain int) (*Window, error) {
	if ctx == nil {
		return nil, errors.New("missing timeline context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if retain < 1 || retain > MaxIndexRows {
		return nil, errSize
	}
	w := &Window{keep: retain}
	f, err := s.openContext(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		return w, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	w.Head, err = s.walk(ctx, f, nil, w)
	if err != nil {
		return nil, err
	}
	return w, nil
}

// Latest searches by insertion order and checks the complete observation
// before returning even when two observations share a fingerprint.
func (w *Window) Latest(obs uint64) (Event, bool, error) {
	left := w.keep
	for i := len(w.frames) - 1; i >= 0 && left > 0; i-- {
		x := w.frames[i]
		e, ok, decoded, err := x.latest(obs, max(0, x.Len()-left), nil, &w.cache)
		w.Decoded += decoded
		if err != nil || ok {
			return e, ok, err
		}
		left -= x.Len()
	}
	return Event{}, false, nil
}

// AtFromEnd retrieves one retained row, with zero selecting the newest.
// A caller can stop at any offset without decoding the remaining pages.
func (w *Window) AtFromEnd(offset int) (Event, error) {
	if offset < 0 || offset >= min(w.keep, w.rows) {
		return Event{}, errSize
	}
	for i := len(w.frames) - 1; ; i-- {
		x := w.frames[i]
		if offset >= x.Len() {
			offset -= x.Len()
			continue
		}
		row := x.Len() - 1 - offset
		rows, decoded, err := w.cache.load(x, row/x.page)
		w.Decoded += decoded
		if err != nil {
			return Event{}, err
		}
		return rows[row%x.page], nil
	}
}

// Recent returns at most n committed rows in chronological order.
func (w *Window) Recent(n int) ([]Event, error) {
	if n < 0 {
		return nil, errSize
	}
	left := min(n, w.keep, w.rows)
	out := make([]Event, left)
	for i := len(w.frames) - 1; left > 0; i-- {
		x := w.frames[i]
		count := min(left, x.Len())
		left -= count
		decoded, err := x.copyRange(out[left:left+count], x.Len()-count, &w.cache)
		w.Decoded += decoded
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AppendIndexed commits an immutable directory and its independent Gorilla
// pages in the same hash-chained write. No separately mutable index exists.
func (s Store) AppendIndexed(expected string, events []Event, page int) (Head, error) {
	return s.appendIndexed(expected, events, page, false)
}

// AppendIndexedV1 commits an FTG2 frame carrying an FGI2 directory over V3
// pages, supporting 0..MaxBlockV1 events and 1..MaxBlockV1 rows per page.
func (s Store) AppendIndexedV1(expected string, events []Event, page int) (Head, error) {
	return s.appendIndexed(expected, events, page, true)
}

func (s Store) appendIndexed(expected string, events []Event, page int, v1 bool) (Head, error) {
	if v1 {
		if len(events) > MaxBlockV1 {
			return Head{}, errSizeV1
		}
	} else if len(events) == 0 || len(events) > MaxBlock {
		return Head{}, errSize
	}
	for i := 1; i < len(events); i++ {
		if events[i].Time < events[i-1].Time {
			return Head{}, errEvent
		}
	}
	data, err := pack(events, page, v1)
	if err != nil {
		return Head{}, err
	}
	blob := make([]byte, 16, 16+len(data))
	if len(events) > 0 {
		binary.LittleEndian.PutUint64(blob, events[0].Time)
		binary.LittleEndian.PutUint64(blob[8:], events[len(events)-1].Time)
	}
	blob = append(blob, data...)
	f, err := s.open(true)
	if err != nil {
		return Head{}, err
	}
	defer f.Close()
	head, err := s.walk(context.Background(), f, nil, &Window{})
	if err != nil {
		return Head{}, err
	}
	if head.Digest != expected {
		return Head{}, errors.New("timeline advanced since recall")
	}
	if len(events) > 0 && events[0].Time < head.Last {
		return Head{}, errors.New("time moved backwards")
	}
	version := "FTG1"
	if v1 {
		version = "FTG2"
	}
	return s.writeFrame(f, head, events, version, blob)
}
