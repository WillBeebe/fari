package main

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/WillBeebe/fari/wire/cmd/media-eval/internal/evalpolicy"
	"github.com/WillBeebe/fari/wire/fari4/media"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

func TestCrossedControlsAndFaults(t *testing.T) {
	s := scene{rate: 1000, frames: [2]frame{{0, 40, "120", bytes.Repeat([]byte{12}, pixels)}, {100, 48, "240", bytes.Repeat([]byte{24}, pixels)}}}
	audio := speech{make([]byte, blockBytes), bytes.Repeat([]byte{0, 128}, blockBytes/2)}
	var r report
	if err := r.evaluate(s, audio); err != nil {
		t.Fatal(err)
	}
	if len(r.Failures) != 0 {
		t.Fatal(r.Failures[0])
	}
	if r.Clean.Correct != 16 || r.Clean.Revised != 16 || r.Clean.WithPreview != 16 || r.Clean.PeakReferencedBytes != pixels*3+2*blockBytes+8 {
		t.Fatalf("clean: %+v", r.Clean)
	}
	for name, c := range r.Controls {
		if *c != (comparison{Pairs: 8, BothCorrect: 8, DecisionFlips: 8}) {
			t.Fatalf("%s: %+v", name, c)
		}
	}
	if r.PayloadChecks != (payloadChecks{Windows: 16, SilenceAbstentions: 16, AudioReversals: 16, RenamedUnchanged: 16}) {
		t.Fatalf("payloads: %+v", r.PayloadChecks)
	}
	if r.Loss.WithGaps != 16 || r.Overload.WithDrops != 16 || r.Overload.PeakReferencedBytes > 3*pixels || r.Skew.Abstained != 16 || r.Uncertainty.Abstained != 16 || r.Skew.WithGaps != 0 || r.Uncertainty.WithGaps != 0 || r.Loss.Abstained != 16 || r.Overload.Abstained != 16 {
		t.Fatalf("faults: %+v", r)
	}
}

func TestJoinUsesTimeAndRejectsAmbiguousEvidence(t *testing.T) {
	// Keep delivery order, decode order and all measured values fixed.
	// Reverse presentation times, then introduce a second possible match.
	s := scene{rate: 1000, frames: [2]frame{
		{0, 80, "10", bytes.Repeat([]byte{12}, pixels)},
		{100, 80, "20", bytes.Repeat([]byte{24}, pixels)},
	}}
	audio := speech{make([]byte, blockBytes), bytes.Repeat([]byte{0, 128}, blockBytes/2)}
	trial := trialID{epoch: 1}
	b := trial.binding(s, "clean")
	contract := evalpolicy.Contract()
	ids := map[media.Kind]string{}
	for _, track := range contract.Tracks {
		ids[track.Kind] = track.ID
	}
	for _, tc := range []struct {
		lateStart int64
		want      string
	}{{100, "yes"}, {10, "abstain"}} {
		session, err := evalpolicy.Open(b)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Cancel()
		observe := func(kind media.Kind, x media.Measurement) error {
			if kind == media.Video {
				if x.Seq == 1 {
					x.Interval = media.Interval{Start: tc.lateStart, End: 180}
				} else {
					x.Interval = media.Interval{Start: 0, End: 80}
				}
			}
			_, err := session.Observe(ids[kind], x)
			return err
		}
		if err := trial.produce(s, audio, 0, b.Interval, ids, observe); err != nil {
			t.Fatal(err)
		}
		var reply rt.Reply
		for _, track := range contract.Tracks {
			reply, err = session.Advance(track.ID, b.Epoch, watermark(b, track))
			if err != nil {
				t.Fatal(err)
			}
		}
		if reply.Verdict != tc.want {
			t.Fatalf("presentation start %d: %+v, want %s", tc.lateStart, reply, tc.want)
		}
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
		if c := r.Controls[name]; c == nil || c.SingleModalityOracleCorrect != 8 {
			t.Fatalf("oracle %s: %+v", name, c)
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
	if _, err := content(b.kind, media.Update{Evidence: []media.Measurement{
		{Source: media.SourceRef{Kind: media.Audio}},
		{Source: media.SourceRef{Kind: media.Text}},
	}}); err == nil {
		t.Fatal("used a second modality")
	}
}

func TestPredictorInputsExcludeWindowMetadata(t *testing.T) {
	u := media.Update{Epoch: 1, Evidence: []media.Measurement{
		{Value: 30, Ref: "a", Source: media.SourceRef{Kind: media.Audio}},
		{Value: 3, Ref: "b", Source: media.SourceRef{Kind: media.Audio}},
	}}
	b := baseline{kind: media.Audio}
	for i := range 2 {
		values, err := content(b.kind, u)
		if err != nil {
			t.Fatal(err)
		}
		if key, err := b.feature(values); err != nil || key != -27 {
			t.Fatal(i, key, err)
		}
		u.Epoch++
		u.Evidence[0].Ref = "renamed"
		u.Evidence[1].Seq++
	}
}

func TestPlacementReplayAndMetadataShortcuts(t *testing.T) {
	a := report{OrderSeed: 20261221, ReferenceSeed: 2048}
	b := a
	other := report{OrderSeed: a.OrderSeed, ReferenceSeed: 1}
	counter := make(oracle)
	var suffixHits int
	for range 30 {
		order := a.placements()
		if !slices.Equal(order, b.placements()) || !slices.Equal(order, other.placements()) {
			t.Fatal("changing references changed placement order")
		}
		var visited [16]bool
		for _, mask := range order {
			if visited[mask] {
				t.Fatal("repeated placement", mask)
			}
			visited[mask] = true
			id := a.nextTrial()
			if id != b.nextTrial() {
				t.Fatal("seed replay failed")
			}
			counter.add(int64(id.epoch%16), label(mask))
			// Simulate substituting reference suffixes for amplitude. The
			// delivery order is still, frame, speech, frame, speech, ...
			next := id.referenceStream()
			next()
			next()
			x := next()
			next()
			y := next()
			if (x[len(x)-1] > y[len(y)-1]) == (mask&sound != 0) {
				suffixHits++
			}
		}
	}
	// The old ordered traversal and reference names both gave 480/480.
	if counter.correct() >= 360 || suffixHits >= 360 || suffixHits <= 120 {
		t.Fatal(counter.correct(), suffixHits)
	}
}

func TestOracleUsesActualPredictorInput(t *testing.T) {
	// Distinct inputs predicting each label exactly must expose a perfect
	// ceiling even when every individual placement bit is balanced.
	leak, constant := make(oracle), make(oracle)
	for mask := range 16 {
		leak.add(int64(mask), label(mask))
		constant.add(1, label(mask))
	}
	if leak.correct() != 16 || constant.correct() != 8 {
		t.Fatal(leak, constant)
	}
}

func TestRecordedControls(t *testing.T) {
	data, err := os.ReadFile("../../../docs/fari4/media-eval.json")
	if err != nil {
		t.Fatal(err)
	}
	var r report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if r.Provenance.SourceSHA256 != evalpolicy.SourceSHA256 || r.Provenance.InterfaceSHA256 != evalpolicy.InterfaceSHA256 {
		t.Fatal("rerun the recorded evaluation for the checked-in timing conversation")
	}
	if err := r.checkRecorded(); err != nil {
		t.Fatal(err)
	}
	r.Controls["audio"].SingleModalityOracleCorrect++
	if err := r.checkRecorded(); err == nil {
		t.Fatal("accepted single-input leakage")
	}
	r.Controls["audio"].SingleModalityOracleCorrect--
	r.compare(trialID{epoch: 3, referenceSeed: 4}, sound, "clean", result{preview: "abstain", guess: "yes"}, "no", "yes")
	if err := r.checkRecorded(); err == nil || len(r.Failures) != 1 || r.Failures[0].ReferenceSeed != 4 || r.Failures[0].ExpectedPreview != "no" {
		t.Fatal("failed preview lost its replay key or passed the controls")
	}
}
