package mediasegment

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

func testKeys(t *testing.T) (nex.Identity, nex.Public, nex.Identity, nex.Public) {
	t.Helper()
	makeID := func() (nex.Identity, nex.Public) {
		id, err := nex.NewIdentity()
		if err != nil {
			t.Fatalf("nex.NewIdentity() failed: %v", err)
		}
		pub, err := id.Public()
		if err != nil {
			t.Fatalf("id.Public() failed: %v", err)
		}
		return id, pub
	}
	ka, pa := makeID()
	kb, pb := makeID()
	return ka, pa, kb, pb
}

func testBundle(t *testing.T) string {
	t.Helper()
	sum := sha256.Sum256([]byte("mediasegment-internal-test-schema/v1\n"))
	pin, err := million.BundleDigest(hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatalf("million.BundleDigest() failed: %v", err)
	}
	return pin
}

func TestSegmentNewValidation(t *testing.T) {
	_, pa, _, pb := testKeys(t)
	bundle := testBundle(t)

	if _, err := New("bad-limit", bundle, pa, pb, 0); err == nil {
		t.Errorf("New(limit=0) = nil error, want error")
	}
	if _, err := New("bad-limit-neg", bundle, pa, pb, -1); err == nil {
		t.Errorf("New(limit=-1) = nil error, want error")
	}
	if _, err := New("", bundle, pa, pb, 1); err == nil {
		t.Errorf("New(empty callID) = nil error, want error")
	}
	if _, err := New("same-peer", bundle, pa, pa, 1); err == nil {
		t.Errorf("New(sender==receiver) = nil error, want error")
	}
	zeroPub := pb
	zeroPub.Signing = make([]byte, len(pb.Signing))
	if _, err := New("zero-signing-key", bundle, pa, zeroPub, 1); err == nil {
		t.Errorf("New(zero signing key) = nil error, want error")
	}
}

func TestSegmentNoPartialWriteOnSecondTurnFailure(t *testing.T) {
	ka, pa, kb, pb := testKeys(t)
	bundle := testBundle(t)

	t.Run("sign_invalid_second_half_prevalidates_before_signing", func(t *testing.T) {
		tx, err := New("internal-sign-preval", bundle, pa, pb, 4)
		if err != nil {
			t.Fatalf("New(tx) failed: %v", err)
		}
		underlyingStream := tx.next
		words := []million.Word{
			{1, 2, 3, 4, 5, 6, 7, 8},
			{9, 10, 11, 12, 13, 14, 15, million.Count}, // invalid glyph in second turn
		}
		raw := make([][]byte, 2)
		if err := tx.Sign(ka, words, raw); err == nil {
			t.Fatalf("tx.Sign(invalid second turn) = nil, want error")
		}
		if underlyingStream.Count() != 0 {
			t.Errorf("underlying stream signed %d turn(s) before rejecting invalid second turn, want 0", underlyingStream.Count())
		}
		if raw[0] != nil || raw[1] != nil {
			t.Errorf("tx.Sign(invalid second turn) wrote partial envelope into raw[0]=len(%d) raw[1]=len(%d), want both nil",
				len(raw[0]), len(raw[1]))
		}
		if tx.Remaining() != 0 || tx.Completed() != 0 {
			t.Errorf("tx counters after failure = (remaining=%d completed=%d), want (0, 0)", tx.Remaining(), tx.Completed())
		}
		if err := tx.Sign(ka, []million.Word{{1}, {2}}, make([][]byte, 2)); !errors.Is(err, ErrClosed) {
			t.Errorf("tx.Sign(after failure) = %v, want %v", err, ErrClosed)
		}
	})

	t.Run("sign_wrong_key_and_bad_shape_retire_cleanly", func(t *testing.T) {
		tx, err := New("internal-sign-wrong-key", bundle, pa, pb, 4)
		if err != nil {
			t.Fatalf("New(tx) failed: %v", err)
		}
		raw := make([][]byte, 2)
		if err := tx.Sign(kb, []million.Word{{1}, {2}}, raw); err == nil {
			t.Fatalf("tx.Sign(wrong key) = nil, want error")
		}
		if raw[0] != nil || raw[1] != nil || tx.Remaining() != 0 || tx.Completed() != 0 {
			t.Errorf("tx after wrong key = (raw=%v remaining=%d completed=%d), want nil/0/0", raw, tx.Remaining(), tx.Completed())
		}
		if err := tx.Sign(ka, []million.Word{{1}, {2}}, make([][]byte, 2)); !errors.Is(err, ErrClosed) {
			t.Errorf("tx.Sign(after wrong key) = %v, want %v", err, ErrClosed)
		}

		// Non-divisible word count vs turn slots retires fail-closed.
		txBadShape, err := New("internal-sign-bad-shape", bundle, pa, pb, 4)
		if err != nil {
			t.Fatalf("New(txBadShape) failed: %v", err)
		}
		if err := txBadShape.Sign(ka, []million.Word{{1}, {2}, {3}}, make([][]byte, 2)); err == nil {
			t.Fatalf("txBadShape.Sign(3 words / 2 turns) = nil, want error")
		}
		if err := txBadShape.Sign(ka, []million.Word{{1}, {2}}, make([][]byte, 2)); !errors.Is(err, ErrClosed) {
			t.Errorf("txBadShape.Sign(retry) = %v, want %v", err, ErrClosed)
		}
	})

	t.Run("open_corrupt_second_half_writes_zero_words", func(t *testing.T) {
		tx, err := New("internal-open-atomic", bundle, pa, pb, 4)
		if err != nil {
			t.Fatalf("New(tx) failed: %v", err)
		}
		rx, err := New("internal-open-atomic", bundle, pa, pb, 4)
		if err != nil {
			t.Fatalf("New(rx) failed: %v", err)
		}
		validWords := []million.Word{
			{11, 22, 33, 44, 55, 66, 77, 88},
			{99, 100, 101, 102, 103, 104, 105, 106},
		}
		raw := make([][]byte, 2)
		if err := tx.Sign(ka, validWords, raw); err != nil {
			t.Fatalf("tx.Sign(valid) failed: %v", err)
		}
		// Corrupt the second turn only.
		raw[1] = raw[1][:len(raw[1])-1]

		out := make([]million.Word, 2)
		if err := rx.Open(raw, out); err == nil {
			t.Fatalf("rx.Open(corrupt second turn) = nil, want error")
		}
		if out[0] != (million.Word{}) || out[1] != (million.Word{}) {
			t.Errorf("rx.Open(corrupt second turn) leaked partial words out=%v, want all zero", out)
		}
		if rx.Remaining() != 0 || rx.Completed() != 0 {
			t.Errorf("rx counters after failure = (remaining=%d completed=%d), want (0, 0)", rx.Remaining(), rx.Completed())
		}
		if err := rx.Open(raw, make([]million.Word, 2)); !errors.Is(err, ErrClosed) {
			t.Errorf("rx.Open(after failure) = %v, want %v", err, ErrClosed)
		}
	})

	t.Run("open_invalid_signed_second_turn_kinds_and_payloads", func(t *testing.T) {
		for _, mode := range []string{"wrong_kind", "bad_length", "bad_nibble", "reserved_id"} {
			t.Run(mode, func(t *testing.T) {
				callID := "internal-open-" + mode
				rx, err := New(callID, bundle, pa, pb, 4)
				if err != nil {
					t.Fatalf("New(rx) failed: %v", err)
				}
				st, err := stream.NewV1(callID, bundle, pa, pb)
				if err != nil {
					t.Fatalf("stream.NewV1() failed: %v", err)
				}
				tok0, err := (million.Word{5, 6, 7, 8, 9, 10, 11, 12}).ToTokens()
				if err != nil {
					t.Fatalf("ToTokens() failed: %v", err)
				}
				turn0, _, err := st.SignAs(pa.ID(), ka, "say", tok0, "")
				if err != nil {
					t.Fatalf("SignAs(turn0) failed: %v", err)
				}

				kind := "say"
				tok1 := append([]uint16(nil), tok0...)
				switch mode {
				case "wrong_kind":
					kind = "teach"
				case "bad_length":
					tok1 = tok1[:len(tok1)-2]
				case "bad_nibble":
					tok1[len(tok1)-1] = 16
				case "reserved_id":
					for i := len(tok1) - 5; i < len(tok1); i++ {
						tok1[i] = 15
					}
				}
				turn1, _, err := st.SignAs(pa.ID(), ka, kind, tok1, "")
				if err != nil {
					t.Fatalf("SignAs(turn1 %s) failed: %v", mode, err)
				}

				out := make([]million.Word, 2)
				if err := rx.Open([][]byte{turn0, turn1}, out); err == nil {
					t.Fatalf("rx.Open(%s) = nil, want error", mode)
				}
				if out[0] != (million.Word{}) || out[1] != (million.Word{}) {
					t.Errorf("rx.Open(%s) leaked partial words out=%v, want all zero", mode, out)
				}
				if err := rx.Open([][]byte{turn0, turn1}, make([]million.Word, 2)); !errors.Is(err, ErrClosed) {
					t.Errorf("rx.Open(retry after %s) = %v, want %v", mode, err, ErrClosed)
				}
			})
		}
	})
}

func TestSegmentRotationCountersAndRecovery(t *testing.T) {
	ka, pa, _, pb := testKeys(t)
	bundle := testBundle(t)

	const limit = 3
	tx, err := New("rot-seg-1", bundle, pa, pb, limit)
	if err != nil {
		t.Fatalf("New(tx) failed: %v", err)
	}
	rx, err := New("rot-seg-1", bundle, pa, pb, limit)
	if err != nil {
		t.Fatalf("New(rx) failed: %v", err)
	}
	if tx.Remaining() != limit || tx.Completed() != 0 || rx.Remaining() != limit || rx.Completed() != 0 {
		t.Fatalf("initial counters = tx(%d,%d) rx(%d,%d), want (%d,0)", tx.Remaining(), tx.Completed(), rx.Remaining(), rx.Completed(), limit)
	}

	var lastRaw [][]byte
	for i := range limit {
		words := []million.Word{
			{million.ID(i), 1, 2, 3, 4, 5, 6, 7},
			{million.ID(i + 10), 11, 12, 13, 14, 15, 16, 17},
			{million.ID(i + 20), 21, 22, 23, 24, 25, 26, 27},
			{million.ID(i + 30), 31, 32, 33, 34, 35, 36, 37},
		}
		raw := make([][]byte, 2)
		if err := tx.Sign(ka, words, raw); err != nil {
			t.Fatalf("tx.Sign(obs %d) failed: %v", i, err)
		}
		out := make([]million.Word, 4)
		if err := rx.Open(raw, out); err != nil {
			t.Fatalf("rx.Open(obs %d) failed: %v", i, err)
		}
		for j := range words {
			if out[j] != words[j] {
				t.Fatalf("obs %d word %d = %v, want %v", i, j, out[j], words[j])
			}
		}
		wantRem := limit - (i + 1)
		wantComp := i + 1
		if tx.Remaining() != wantRem || tx.Completed() != wantComp || rx.Remaining() != wantRem || rx.Completed() != wantComp {
			t.Fatalf("step %d counters = tx(%d,%d) rx(%d,%d), want (%d,%d)",
				i, tx.Remaining(), tx.Completed(), rx.Remaining(), rx.Completed(), wantRem, wantComp)
		}
		lastRaw = raw
	}

	// Exhausted segment rejects further steps with ErrClosed.
	if err := tx.Sign(ka, []million.Word{{1}, {2}}, make([][]byte, 2)); !errors.Is(err, ErrClosed) {
		t.Fatalf("tx.Sign(exhausted) = %v, want %v", err, ErrClosed)
	}
	if err := rx.Open(lastRaw, make([]million.Word, 4)); !errors.Is(err, ErrClosed) {
		t.Fatalf("rx.Open(exhausted) = %v, want %v", err, ErrClosed)
	}

	// Clean recovery rotates to a fresh call ID with consistent state.
	tx2, err := New("rot-seg-2", bundle, pa, pb, 2)
	if err != nil {
		t.Fatalf("New(tx2) failed: %v", err)
	}
	rx2, err := New("rot-seg-2", bundle, pa, pb, 2)
	if err != nil {
		t.Fatalf("New(rx2) failed: %v", err)
	}
	words := []million.Word{{42, 43, 44, 45, 46, 47, 48, 49}}
	raw := make([][]byte, 1)
	if err := tx2.Sign(ka, words, raw); err != nil {
		t.Fatalf("tx2.Sign() failed: %v", err)
	}
	out := make([]million.Word, 1)
	if err := rx2.Open(raw, out); err != nil || out[0] != words[0] {
		t.Fatalf("rx2.Open() = (%v, %v), want (%v, nil)", out[0], err, words[0])
	}
	if tx2.Remaining() != 1 || tx2.Completed() != 1 || rx2.Remaining() != 1 || rx2.Completed() != 1 {
		t.Fatalf("rotated counters = tx2(%d,%d) rx2(%d,%d), want (1,1)", tx2.Remaining(), tx2.Completed(), rx2.Remaining(), rx2.Completed())
	}
}

func TestSegmentNilClosedAndConcurrentOpen(t *testing.T) {
	ka, pa, _, pb := testKeys(t)
	bundle := testBundle(t)

	var nilSeg *Segment
	nilSeg.Close()
	if nilSeg.Remaining() != 0 || nilSeg.Completed() != 0 {
		t.Errorf("nil Segment counters = (%d, %d), want (0, 0)", nilSeg.Remaining(), nilSeg.Completed())
	}
	if err := nilSeg.Sign(ka, []million.Word{{1}}, make([][]byte, 1)); !errors.Is(err, ErrClosed) {
		t.Errorf("nilSeg.Sign() = %v, want %v", err, ErrClosed)
	}
	if err := nilSeg.Open(make([][]byte, 1), make([]million.Word, 1)); !errors.Is(err, ErrClosed) {
		t.Errorf("nilSeg.Open() = %v, want %v", err, ErrClosed)
	}

	tx, err := New("concurrent-internal", bundle, pa, pb, 4)
	if err != nil {
		t.Fatalf("New(tx) failed: %v", err)
	}
	rx, err := New("concurrent-internal", bundle, pa, pb, 4)
	if err != nil {
		t.Fatalf("New(rx) failed: %v", err)
	}
	want := []million.Word{{7, 8, 9, 10, 11, 12, 13, 14}, {15, 16, 17, 18, 19, 20, 21, 22}}
	raw := make([][]byte, 2)
	if err := tx.Sign(ka, want, raw); err != nil {
		t.Fatalf("tx.Sign() failed: %v", err)
	}

	type outcome struct {
		err error
		out []million.Word
	}
	resCh := make(chan outcome, 2)
	for range 2 {
		go func() {
			out := make([]million.Word, 2)
			err := rx.Open(raw, out)
			resCh <- outcome{err: err, out: out}
		}()
	}
	o1, o2 := <-resCh, <-resCh
	if (o1.err == nil) == (o2.err == nil) {
		t.Fatalf("concurrent duplicate Open outcomes = (%v, %v), want exactly one success and one error", o1.err, o2.err)
	}
	winner, loser := o1, o2
	if o2.err == nil {
		winner, loser = o2, o1
	}
	if winner.out[0] != want[0] || winner.out[1] != want[1] {
		t.Errorf("winner.out = %v, want %v", winner.out, want)
	}
	if loser.out[0] != (million.Word{}) || loser.out[1] != (million.Word{}) {
		t.Errorf("loser.out = %v, want all zero", loser.out)
	}
	if rx.Completed() != 1 || rx.Remaining() != 0 {
		t.Errorf("rx post-duplicate counters = (completed=%d remaining=%d), want (1, 0)", rx.Completed(), rx.Remaining())
	}
}
