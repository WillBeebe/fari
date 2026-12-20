package observation

import (
	"context"
	"image"
	"math"
	"strings"
	"testing"
	"time"
)

const epoch = 7

func still(y uint8) image.Image {
	return &image.Gray{Pix: []uint8{y, y}, Stride: 2, Rect: image.Rect(5, -1, 7, 0)}
}

func pcm(level int16) []int16 {
	out := make([]int16, 320)
	for i := range out {
		out[i] = level
	}
	return out
}

func replay(t *testing.T, events ...Event) []Report {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	in, out := Open(ctx, epoch)
	go func() {
		defer close(in)
		for _, e := range events {
			select {
			case in <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	var got []Report
	for r := range out {
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		got = append(got, r)
	}
	if len(got) != len(events) {
		t.Fatalf("%d events yielded %d reports", len(events), len(got))
	}
	return got
}

func TestInterleavings(t *testing.T) {
	// All 6!/(2!×2!) permutations preserving order within each timed lane.
	events := []Event{Cue(epoch, "together"), Still(epoch, still(127)),
		Video(epoch, 0, still(50)), Video(epoch, 1, still(200)),
		Audio(epoch, 0, pcm(0)), Audio(epoch, 1, pcm(-1500))}
	var count int
	var visit func([]Event, int)
	visit = func(prefix []Event, used int) {
		if len(prefix) == len(events) {
			got := replay(t, append(prefix, End(epoch))...)
			for i, r := range got[:6] {
				want := "waiting"
				if i == 5 {
					want = "ready"
				}
				if r != (Report{State: want}) {
					t.Fatalf("before end #%d: %+v", i, r)
				}
			}
			if got[6] != (Report{State: "complete", Verdict: "match"}) {
				t.Fatalf("replay %d: %+v", count, got)
			}
			count++
			return
		}
		for i, e := range events {
			if used&(1<<i) != 0 || (i == 3 || i == 5) && used&(1<<(i-1)) == 0 {
				continue
			}
			visit(append(prefix, e), used|(1<<i))
		}
	}
	visit(nil, 0)
	if count != 180 {
		t.Fatal(count)
	}
}

func TestEachInputChangesVerdict(t *testing.T) {
	for _, tc := range []struct {
		text              string
		reference, v0, v1 uint8
		a0, a1            int16
		want              string
	}{
		{"together", 128, 127, 128, 999, 1000, "match"},
		{"together", 128, 128, 127, 999, 1000, "mismatch"},
		{"together", 128, 127, 128, 1000, 999, "mismatch"},
		{"apart", 128, 127, 128, 999, 1000, "mismatch"},
		{"apart", 128, 128, 127, 999, 1000, "match"},
		{"together", 127, 127, 128, 999, 1000, "unclear"},
		{"together", 128, 127, 128, 0, 0, "unclear"},
		{"together", 128, 127, 128, 0, math.MinInt16, "match"},
		{"同時", 128, 127, 128, 999, 1000, "unclear"},
	} {
		got := replay(t, Cue(epoch, tc.text), Still(epoch, still(tc.reference)),
			Audio(epoch, 0, pcm(tc.a0)), Audio(epoch, 1, pcm(tc.a1)),
			Video(epoch, 0, still(tc.v0)), Video(epoch, 1, still(tc.v1)), End(epoch))
		if got[6].Verdict != tc.want {
			t.Fatalf("%+v: %+v", tc, got)
		}
	}
}

func TestAdmissionAndFence(t *testing.T) {
	got := replay(t, End(epoch-1), Cue(epoch, "together"), Cue(epoch, "apart"),
		Video(epoch, 1, still(255)), Video(epoch, 0, still(0)), Video(epoch, 0, still(255)),
		Video(epoch, 1, still(255)), Video(epoch, 2, still(255)), Audio(epoch+1, 0, pcm(5000)),
		Audio(epoch, 0, pcm(0)), Audio(epoch, 1, pcm(2000)), Still(epoch, still(128)),
		End(epoch), End(epoch), Cancel(epoch), Audio(epoch, 1, pcm(0)))
	for i, want := range []string{"wrong_epoch", "waiting", "duplicate", "gap", "waiting", "duplicate",
		"waiting", "full", "wrong_epoch", "waiting", "waiting", "ready", "complete", "late", "late", "late"} {
		result := Report{State: want}
		if want == "complete" {
			result.Verdict = "match"
		}
		if got[i] != result {
			t.Errorf("report %d got %+v want %+v", i, got[i], result)
		}
	}
}

func TestDropCancelAndEarlyEnd(t *testing.T) {
	all := []Event{Cue(epoch, "together"), Still(epoch, still(120)), Video(epoch, 0, still(0)),
		Video(epoch, 1, still(150)), Audio(epoch, 0, pcm(0)), Audio(epoch, 1, pcm(2000))}
	for n := 0; n <= len(all); n++ {
		for _, fence := range []Event{End(epoch), Cancel(epoch)} {
			if n == len(all) && fence == End(epoch) {
				continue
			}
			got := replay(t, append(all[:n:n], fence, Audio(epoch, 1, pcm(2000)), End(epoch))...)
			want := "cancelled"
			if fence == End(epoch) {
				want = "incomplete"
			}
			if got[n].State != want || got[n+1].State != "late" || got[n+2].State != "late" {
				t.Fatalf("prefix %d: %+v", n, got)
			}
			for _, r := range got {
				if r.Verdict != "" {
					t.Fatal(r)
				}
			}
		}
	}
	if got := replay(t, all...); got[5] != (Report{State: "ready"}) {
		t.Fatal(got)
	}
}

func TestPayloadBoundsAndOwnership(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	audio := pcm(0)
	frame, sound := Video(epoch, 0, img), Audio(epoch, 0, audio)
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for i := range audio {
		audio[i] = 3000
	}
	got := replay(t, Event{}, Cue(epoch, ""), Cue(epoch, "\xff"), Cue(epoch, strings.Repeat("é", 25)),
		Still(epoch, nil), Video(epoch, 0, image.NewGray(image.Rectangle{})), Still(epoch, image.NewGray(image.Rect(0, 0, 65, 1))),
		Audio(epoch, 0, audio[:319]), Audio(epoch, 0, append(audio, 0)), Video(epoch, math.MaxUint64, still(0)),
		Cue(epoch, "together"), Still(epoch, still(128)), frame, sound, Video(epoch, 1, img), Audio(epoch, 1, audio), End(epoch))
	for i, r := range got[:9] {
		if r.State != "invalid" {
			t.Errorf("invalid payload #%d: %+v", i, r)
		}
	}
	if got[9].State != "gap" || got[len(got)-1].Verdict != "match" {
		t.Fatal(got)
	}
}

func TestOwnerCancellationWhileBackpressured(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	in, out := Open(ctx, epoch)
	// Once the owner blocks on the first report, exactly two more events fit.
	for range 3 {
		select {
		case in <- Cue(epoch, "together"):
		case <-time.After(time.Second):
			t.Fatal("owner did not start")
		}
	}
	select {
	case in <- End(epoch):
		t.Fatal("full queue accepted another event")
	default:
	}
	cancel()
	timer := time.After(time.Second)
	for {
		select {
		case r, ok := <-out:
			if !ok {
				return
			}
			if r.Verdict != "" {
				t.Fatal(r)
			}
		case <-timer:
			t.Fatal("owner failed to stop")
		}
	}
}
