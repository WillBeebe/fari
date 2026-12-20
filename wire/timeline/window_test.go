package timeline

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func windowEvents(n int) []Event {
	rows := make([]Event, n)
	for i := range rows {
		rows[i] = Event{Time: uint64(i), Observation: uint64(i), Decision: uint64(n - i), Confidence: 0.5}
	}
	return rows
}

func TestWindowRetainsOneDecodedPage(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "ada"}
	rows := windowEvents(64)
	head, err := s.AppendIndexed("", rows, 16)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Window(64)
	if err != nil || w.Head != head || w.Decoded != 0 {
		t.Fatal(w, err)
	}

	for range 5 {
		recent, err := w.Recent(8)
		if err != nil || !slices.Equal(recent, rows[56:]) {
			t.Fatalf("recent: %v %v", recent, err)
		}
		clear(recent) // Caller-owned output must never alias the cached page.
		for i, want := range rows[56:] {
			got, ok, err := w.Latest(want.Observation)
			if err != nil || !ok || got != want {
				t.Fatal(i, got, ok, err)
			}
			if got, err := w.AtFromEnd(7 - i); err != nil || got != want {
				t.Fatal(i, got, err)
			}
		}
		if _, ok, err := w.Latest(900); err != nil || ok {
			t.Fatal(ok, err)
		}
		if w.Decoded != 16 {
			t.Fatalf("decoded %d rows for one 16-row page", w.Decoded)
		}
	}
	// Moving to another page evicts the first, even within the same frame.
	for _, tc := range []struct{ offset, decoded int }{{16, 32}, {17, 32}, {0, 48}} {
		got, err := w.AtFromEnd(tc.offset)
		if err != nil || got != rows[63-tc.offset] || w.Decoded != tc.decoded {
			t.Fatalf("%+v: got %v decoded %d err %v", tc, got, w.Decoded, err)
		}
	}
	// A separate reader visits only the first requested page before stopping.
	next, err := s.Window(64)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := next.AtFromEnd(47); err != nil || got != rows[16] || next.Decoded != 16 {
		t.Fatal(got, next.Decoded, err)
	}
}

func TestWindowRetentionAcrossFrames(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "luna"}
	rows := windowEvents(24)
	rows[22].Observation = rows[14].Observation
	var head Head
	for i := 0; i < len(rows); i += 8 {
		var err error
		head, err = s.AppendIndexed(head.Digest, rows[i:i+8], 8)
		if err != nil {
			t.Fatal(err)
		}
	}
	w, err := s.Window(11) // One dropped frame, five expired rows on the oldest retained page.
	if err != nil || w.Head != head || len(w.frames) != 2 || w.Decoded != 0 {
		t.Fatal(w, err)
	}
	// All frames use page number zero, with different contents.
	for _, tc := range []struct{ row, decoded int }{{23, 8}, {13, 16}, {22, 24}} {
		got, ok, err := w.Latest(rows[tc.row].Observation)
		if err != nil || !ok || got != rows[tc.row] || w.Decoded != tc.decoded {
			t.Fatalf("%+v: got %v found %v decoded %d err %v", tc, got, ok, w.Decoded, err)
		}
	}
	got, err := w.Recent(100)
	if err != nil || !slices.Equal(got, rows[13:]) {
		t.Fatal(got, err)
	}
	for _, want := range rows[:13] {
		if _, ok, err := w.Latest(want.Observation); err != nil || ok {
			t.Fatal("expired", want, ok, err)
		}
	}
	for i, want := range rows[13:] {
		if got, err := w.AtFromEnd(10 - i); err != nil || got != want {
			t.Fatal(i, got, err)
		}
	}
	for _, bad := range []int{-1, 11, 24} {
		if _, err := w.AtFromEnd(bad); err == nil {
			t.Fatal("accepted offset", bad)
		}
	}
	if _, err := w.Recent(-1); err == nil {
		t.Fatal("accepted negative count")
	}
	if got, err := w.Recent(0); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	h, err := s.Read(nil)
	if err != nil || h != head {
		t.Fatal(h, err)
	}
}

func TestWindowLegacyAndIndexed(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "somerville"}
	rows := windowEvents(32)
	// Exercise all three formats without an index, then append a new indexed block.
	v1, err := Encode(rows[:8])
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.open(true)
	if err != nil {
		t.Fatal(err)
	}
	head, err := s.writeFrame(f, Head{}, rows[:8], "FTM1", v1)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	head, err = s.Append(head.Digest, rows[8:23]) // FTM2
	if err != nil {
		t.Fatal(err)
	}
	head, err = s.Append(head.Digest, rows[23:24]) // FTR1
	if err != nil {
		t.Fatal(err)
	}
	head, err = s.AppendIndexed(head.Digest, rows[24:], 4)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Window(29)
	if err != nil || w.Head != head || w.Decoded != 24 {
		t.Fatal(w, err)
	}
	if got, err := w.AtFromEnd(0); err != nil || got != rows[31] || w.Decoded != 28 {
		t.Fatal(got, w.Decoded, err)
	}
	recent, err := w.Recent(32)
	if err != nil || !slices.Equal(recent, rows[3:]) {
		t.Fatal(recent, err)
	}
	for i, want := range rows {
		got, ok, err := w.Latest(want.Observation)
		if err != nil || ok != (i >= 3) || ok && got != want {
			t.Fatal(i, got, ok, err)
		}
	}
	h, err := s.Read(nil)
	if err != nil || h != head {
		t.Fatal(h, err)
	}
}

func TestWindowEmptyStaleAndCorrupt(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "ada"}
	for _, retain := range []int{0, MaxIndexRows + 1} {
		if _, err := s.Window(retain); err == nil {
			t.Fatal("accepted retention", retain)
		}
	}
	w, err := s.Window(8)
	if err != nil || w.Head != (Head{}) {
		t.Fatal(w, err)
	}
	if _, err := w.AtFromEnd(0); err == nil {
		t.Fatal("read empty window")
	}
	rows := windowEvents(24)
	head, err := s.AppendIndexed("", rows[:8], 4)
	if err != nil {
		t.Fatal(err)
	}
	head, err = s.AppendIndexed(head.Digest, rows[8:16], 4)
	if err != nil {
		t.Fatal(err)
	}
	before := readFile(t, s)
	if _, err := s.AppendIndexed(w.Head.Digest, rows[16:], 4); err == nil {
		t.Fatal("accepted stale head")
	}
	if _, err := s.AppendIndexed(head.Digest, rows[:8], 4); err == nil {
		t.Fatal("accepted clock regression")
	}
	if _, err := s.AppendIndexed(head.Digest, []Event{{Time: 20}, {Time: 19}}, 1); err == nil {
		t.Fatal("clock reset across pages")
	}
	if !bytes.Equal(before, readFile(t, s)) {
		t.Fatal("failed writes changed journal")
	}
	before[headerSize+16] ^= 1 // Even an expired frame must pass digest verification.
	path, err := s.path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	if w, err := s.Window(8); err == nil || w != nil {
		t.Fatal("returned damaged history")
	}
	if _, err := s.AppendIndexed(head.Digest, rows[16:], 4); err == nil {
		t.Fatal("appended past damaged history")
	}
}

func TestWindowContextDeadlineWhileWriterHoldsLock(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "reader"}
	head, err := s.AppendIndexed("", windowEvents(8), 4)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := s.open(true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	type result struct {
		w   *Window
		err error
	}
	done := make(chan result, 1)
	go func() {
		w, err := s.WindowContext(ctx, 4)
		done <- result{w, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(2 * time.Second):
		writer.Close()
		t.Fatal("window still waiting on writer after deadline")
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if r.w != nil || !errors.Is(r.err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline with no window, got %v, %v", r.w, r.err)
	}
	w, err := s.WindowContext(t.Context(), 4)
	if err != nil || w.Head != head || w.Decoded != 0 {
		t.Fatalf("fresh reader after deadline: %v, %v", w, err)
	}
}

func TestWindowContextCancellationBetweenFrames(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "reader"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if w, err := s.WindowContext(ctx, 1); w != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled open on missing file: %v, %v", w, err)
	}
	rows := windowEvents(2)
	head, err := s.Append("", rows[:1])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(head.Digest, rows[1:]); err != nil {
		t.Fatal(err)
	}
	f, err := s.open(false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	visits := 0
	partial, err := s.walk(ctx, f, func([]Event) error {
		visits++
		cancel()
		return nil
	}, nil)
	if !errors.Is(err, context.Canceled) || visits != 1 || partial != (Head{}) {
		t.Fatalf("canceled scan exposed partial state: %v, %v, visits %d", partial, err, visits)
	}
}

func TestWindowLegacySkipsPackBeforeEvictionAndCacheHit(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "legacywin"}
	rows := windowEvents(64)
	var head Head
	for i := 0; i < len(rows); i += 16 {
		var err error
		head, err = s.Append(head.Digest, rows[i:i+16])
		if err != nil {
			t.Fatal(err)
		}
	}
	w, err := s.Window(12)
	if err != nil || w.Head != head || len(w.frames) != 1 || w.Decoded != 16 {
		t.Fatalf("cached tail window: head=%+v frames=%d decoded=%d err=%v", w.Head, len(w.frames), w.Decoded, err)
	}
	recent, err := w.Recent(12)
	if err != nil || !slices.Equal(recent, rows[52:]) {
		t.Fatalf("recent=%v err=%v", recent, err)
	}
}
