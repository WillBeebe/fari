package timeline

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"syscall"
	"testing"
	"testing/iotest"
)

func TestStreamDurableHeads(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "luna"}
	h, err := s.Append("", []Event{{Time: 5}})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := s.path()
	rows := []Event{{Time: 5}, {Time: 6, Confidence: math.Copysign(0, -1)}, {Time: 7}, {Time: 8, Confidence: 1}}
	r := bytes.NewReader(Raw(rows))
	var heads []Head
	err = s.Stream(h.Digest, 2, iotest.OneByteReader(r), func(next Head) error {
		i := len(heads)
		if r.Len() != 32*(len(rows)-2*i) || next.Events != uint64(1+2*i) || next.Blocks != uint64(1+i) {
			t.Fatalf("ack %d: %d bytes remaining, head %+v", i, r.Len(), next)
		}
		if i == 0 && next != h {
			t.Fatal("incorrect initial ack", next)
		}
		if i > 0 && next.Digest == heads[i-1].Digest {
			t.Fatal("repeated digest")
		}
		// Use an independent descriptor. Another writer must not interleave
		// between the initial verification and the final acknowledgement.
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("seat lock missing: %v", err)
		}
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if uint64(st.Size()) != next.FileBytes {
			t.Fatal("ack before complete write")
		}
		heads = append(heads, next)
		return nil
	})
	if err != nil || len(heads) != 3 {
		t.Fatal(err, heads)
	}
	var got []Event
	actual, err := s.Read(func(batch []Event) error { got = append(got, batch...); return nil })
	if err != nil || actual != heads[2] || !bytes.Equal(Raw(got[1:]), Raw(rows)) {
		t.Fatal(actual, err)
	}
}

func TestStreamStopsAtFirstFailure(t *testing.T) {
	stop := errors.New("acknowledgement unavailable")
	for failAt := range 3 {
		s := Store{Dir: t.TempDir(), Seat: "ada"}
		r := bytes.NewReader(Raw([]Event{{Time: 1}, {Time: 2}, {Time: 3}}))
		n := 0
		err := s.Stream("", 1, r, func(Head) error {
			if n == failAt {
				return stop
			}
			n++
			return nil
		})
		if !errors.Is(err, stop) || r.Len() != 32*(3-failAt) {
			t.Fatal("read past failed ack", err, r.Len())
		}
		h, err := s.Read(nil)
		if err != nil || h.Events != uint64(failAt) {
			t.Fatal("unexpected durable count", h, err)
		}
		if failAt > 0 {
			acked := false
			err = s.Stream("", 1, r, func(Head) error { acked = true; return nil })
			if err == nil || acked || r.Len() != 32*(3-failAt) {
				t.Fatal("stale retry accepted")
			}
		}
		if err = s.Stream(h.Digest, 1, r, func(Head) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if next, err := s.Read(nil); err != nil || next.Events != 3 {
			t.Fatal("incorrect resume", next, err)
		}
	}
}

func TestStreamInvalidBatch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		bad     []byte
		partial bool
	}{
		{"incomplete row", []byte{0}, true},
		{"incomplete batch", Raw([]Event{{Time: 3}}), true},
		{"backwards", Raw([]Event{{Time: 1}, {Time: 3}}), false},
		{"unordered", Raw([]Event{{Time: 4}, {Time: 3}}), false},
		{"nonfinite", Raw([]Event{{Time: 3}, {Time: 4, Confidence: math.Inf(1)}}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Store{Dir: t.TempDir(), Seat: "ada"}
			input := append(Raw([]Event{{Time: 1}, {Time: 2}}), tc.bad...)
			acks := 0
			err := s.Stream("", 2, bytes.NewReader(input), func(Head) error { acks++; return nil })
			if err == nil || acks != 2 || errors.Is(err, io.ErrUnexpectedEOF) != tc.partial {
				t.Fatal(err, acks)
			}
			if h, err := s.Read(nil); err != nil || h.Events != 2 || h.Last != 2 {
				t.Fatal("failed batch persisted", h, err)
			}
		})
	}
}

func TestStreamPreflight(t *testing.T) {
	s := Store{Dir: t.TempDir(), Seat: "ada"}
	count := 0
	ack := func(Head) error { count++; return nil }
	for _, n := range []int{-1, 0, MaxBlock + 1} {
		if err := s.Stream("", n, bytes.NewReader(nil), ack); err == nil {
			t.Fatal("invalid size", n)
		}
	}
	if s.Stream("", 1, nil, ack) == nil || s.Stream("", 1, bytes.NewReader(nil), nil) == nil {
		t.Fatal("missing stream argument")
	}
	if err := s.Stream("", MaxBlock, bytes.NewReader(nil), ack); err != nil || count != 1 {
		t.Fatal("clean empty input", err, count)
	}
	path, _ := s.path()
	if err := os.WriteFile(path, []byte("torn"), 0600); err != nil {
		t.Fatal(err)
	}
	r := bytes.NewReader(Raw([]Event{{}}))
	if err := s.Stream("", 1, r, ack); err == nil || count != 1 || r.Len() != 32 {
		t.Fatal("consumed input for damaged chain", err, count)
	}
}
