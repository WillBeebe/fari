package main

import (
	"bytes"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/media"
)

func TestCrossedControlsAndFaults(t *testing.T) {
	s := scene{rate: 1000, frames: [2]frame{{0, 40, "120", bytes.Repeat([]byte{12}, pixels)}, {100, 48, "240", bytes.Repeat([]byte{24}, pixels)}}}
	audio := speech{make([]byte, blockBytes), bytes.Repeat([]byte{0, 128}, blockBytes/2)}
	var r report
	if err := r.evaluate(s, audio); err != nil {
		t.Fatal(err)
	}
	if r.Clean.Correct != 16 || r.Clean.Revised != 16 || r.Clean.WithPreview != 16 || r.Clean.PeakReferencedBytes != pixels*3+2*blockBytes+8 {
		t.Fatalf("clean: %+v", r.Clean)
	}
	for name, c := range r.Controls {
		if *c != (comparison{Pairs: 8, BothCorrect: 8, DecisionFlips: 8, SingleModalityOracleCorrect: 8}) {
			t.Fatalf("%s: %+v", name, c)
		}
	}
	if r.Loss.WithGaps != 16 || r.Overload.WithDrops != 16 || r.Overload.PeakReferencedBytes > 3*pixels || r.Skew.Abstained != 16 || r.Uncertainty.Abstained != 16 || r.Skew.WithGaps != 0 || r.Uncertainty.WithGaps != 0 || r.Loss.Abstained != 16 || r.Overload.Abstained != 16 {
		t.Fatalf("faults: %+v", r)
	}
}

func TestJoinUsesTimeAndRejectsAmbiguousEvidence(t *testing.T) {
	// Decode order and delivery order disagree with presentation time.
	clock := media.Clock{ID: "wall", Num: 1, Den: 1000}
	u := media.Update{Clock: clock, Evidence: []media.Measurement{
		{Text: &media.TextInfo{UTF8: "together"}},
		{Image: &media.ImageInfo{}, Value: 20},
		{Video: &media.VideoInfo{}, Value: 10, Interval: media.Interval{Start: 100, End: 200}},
		{Video: &media.VideoInfo{}, Value: 20, Interval: media.Interval{Start: 0, End: 80}},
		{Audio: &media.AudioInfo{}, Value: 700, Interval: media.Interval{Start: 35, End: 55}},
		{Audio: &media.AudioInfo{}, Value: 100, Interval: media.Interval{Start: 135, End: 155}},
	}}
	for i := range u.Evidence {
		u.Evidence[i].Source.Clock = clock
	}
	if a, err := answer(u); err != nil || a != "yes" {
		t.Fatalf("wrong join: %s %v", a, err)
	}
	u.Evidence[4].Interval.End = 150
	if a, err := answer(u); err != nil || a != "abstain" {
		t.Fatalf("ambiguous join: %s %v", a, err)
	}
}

func TestHeldOutSingleModality(t *testing.T) {
	sample := func(name string, v byte) fold {
		s := scene{rate: 1000, frames: [2]frame{{0, 40, "120", bytes.Repeat([]byte{v}, pixels)}, {100, 48, "240", bytes.Repeat([]byte{v + 1}, pixels)}}}
		audio := speech{make([]byte, blockBytes), bytes.Repeat([]byte{0, v}, blockBytes/2)}
		return fold{s, []voice{{name, []speech{audio}}}}
	}
	a, b := sample("a", 10), sample("b", 30)
	var r report
	if err := r.score(a, b); err != nil {
		t.Fatal(err)
	}
	if r.Clean.Windows != 16 || r.HeldOutScenes != 1 || r.HeldOutSpeakers != 1 || r.SpeechExcerpts != 1 {
		t.Fatalf("scored the training fold: %+v", r)
	}
	for name, peak := range map[string]uint64{"audio": 2 * blockBytes, "frames": 2 * pixels, "image": pixels, "text": 8} {
		s := r.Singles[name]
		if s == nil || s.Correct != 8 || s.Windows != 16 || s.Abstained != 0 || s.WithPreview != 16 || s.PeakReferencedBytes != peak {
			t.Fatalf("baseline %s: %+v", name, s)
		}
	}
	for _, bad := range []fold{{a.clip, b.voices}, {b.clip, a.voices}, sample("a", 30), {b.clip, []voice{{"b", a.voices[0].samples}}}} {
		if err := disjoint(a, bad); err == nil {
			t.Fatal("accepted shared scene, speaker or excerpt")
		}
	}
}

func TestBaselineVotes(t *testing.T) {
	b := baseline{kind: media.Audio, votes: map[int64]int{-2: 2, 2: -2, 7: 0}}
	if b.predict(0) != "yes" || b.predict(1) != "no" || b.predict(7) != "no" {
		t.Fatal("nearest training votes or tie break")
	}
	if _, err := b.feature(media.Update{Evidence: []media.Measurement{
		{Source: media.SourceRef{Kind: media.Audio}},
		{Source: media.SourceRef{Kind: media.Text}},
	}}); err == nil {
		t.Fatal("used a second modality")
	}
}
