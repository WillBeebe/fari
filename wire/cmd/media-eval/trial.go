package main

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/WillBeebe/fari/wire/cmd/media-eval/internal/evalpolicy"
	m "github.com/WillBeebe/fari/wire/fari4/media"
)

// A bit swaps exactly one source. Ground truth uses block identity and
// placement, never the measurements used in the prediction.
const (
	sound = 1 << iota
	video
	image
	text
)

func label(mask int) string {
	accent := 1 ^ (mask & sound)
	selected := (mask&video)>>1 ^ (mask&image)>>2
	if (accent == selected) != (mask&text != 0) {
		return "yes"
	}
	return "no"
}

type result struct {
	guess, preview       string
	first, final         time.Duration
	bytes, gaps, dropped uint64
	feature              int64
}

func graySum(b []byte) uint64 {
	var s uint64
	for _, v := range b {
		s += uint64(v)
	}
	return s
}

// Only evidence delivered by the window participates in a decision. A
// missing, ambiguous or non-overlapping time assignment cannot be guessed.
func answer(u m.Update) (string, error) {
	if u.Abstain || u.Uncertain || u.Gaps != 0 {
		return "abstain", nil
	}
	var cue string
	var still *m.Measurement
	var frames, blocks []int
	for i := range u.Evidence {
		v := &u.Evidence[i]
		switch {
		case v.Image != nil:
			still = v
		case v.Text != nil:
			cue = v.Text.UTF8
		case v.Video != nil:
			frames = append(frames, i)
		case v.Audio != nil:
			blocks = append(blocks, i)
		}
	}
	if still == nil || len(frames) != 2 || len(blocks) != 2 {
		return "abstain", nil
	}
	var dist, level [2]uint64
	var seen [2]bool
	for i, index := range frames {
		f := u.Evidence[index]
		dist[i] = max(f.Value, still.Value) - min(f.Value, still.Value)
		count := 0
		for j, block := range blocks {
			possible, certain, err := u.Overlap(index, block)
			if err != nil {
				return "", err
			}
			if possible && !certain {
				return "abstain", nil
			}
			if certain {
				if seen[j] {
					return "abstain", nil
				}
				seen[j] = true
				count++
				level[i] = u.Evidence[block].Value
			}
		}
		if count != 1 {
			return "abstain", nil
		}
	}
	return evalpolicy.Answer(cue, dist[0], dist[1], level[0], level[1])
}

func run(s scene, pair speech, mask int, fault string, epoch uint64, single *baseline) (r result, err error) {
	started := time.Now()
	// Keep both blocks in the window even under the largest perturbation.
	// A failed join must be caused by internal misalignment, not a clipped edge.
	padding := int64(s.rate/5 + 1)
	span := m.Interval{Start: -padding, End: s.frames[1].pts + s.frames[1].duration + padding}
	mapping := m.Mapping{}
	switch fault {
	case "skew":
		mapping.Offset = int64(s.rate / 20)
	case "uncertainty":
		mapping.Error = s.rate/10 + 1
	}
	tracks := []m.Track{
		{ID: "still", Source: "reference", Kind: m.Image},
		{ID: "frames", Source: "clip", Kind: m.Video},
		{ID: "speech", Source: "comlink", Kind: m.Audio, Clock: m.Clock{ID: "pcm", Num: 1, Den: 16000}, Mapping: &mapping},
		{ID: "caption", Source: "prompt", Kind: m.Text},
	}
	predict := answer
	if single != nil {
		for _, track := range tracks {
			if track.Kind == single.kind {
				tracks = []m.Track{track}
				break
			}
		}
		predict = func(u m.Update) (string, error) {
			if u.Preview && len(u.Evidence) < 2 && (single.kind == m.Audio || single.kind == m.Video) {
				return "abstain", nil
			}
			key, err := single.feature(u)
			if err != nil {
				return "", err
			}
			r.feature = key
			return single.predict(key), nil
		}
	}
	cfg := m.Config{Scope: "experiment", Audience: "reader", Epoch: epoch, Clock: m.Clock{ID: "pts", Num: 1, Den: s.rate}, Interval: span, Tracks: tracks, MaxEvents: 8, MaxBytes: 16384}
	if fault == "overload" {
		cfg.MaxBytes = pixels * 3
	}
	w, err := m.NewWindow(cfg)
	if err != nil {
		return r, err
	}
	defer w.Cancel()
	permits := map[string]m.Permit{}
	for _, t := range tracks {
		p, err := w.Permit(t.ID, cfg.Audience)
		if err != nil {
			return r, err
		}
		permits[t.ID] = p
	}
	send := func(id string, x m.Measurement) error {
		x.Epoch = epoch
		u, err := w.Observe(permits[id], x)
		if err != nil {
			return fmt.Errorf("observe %s: %w", id, err)
		}
		if u.Preview && r.first == 0 {
			r.preview, err = predict(u)
			r.first = time.Since(started)
		}
		return err
	}
	layout := m.ImageInfo{Width: width, Height: height, Orientation: 1, ColorSpace: "gray8"}
	idx := (mask & image) >> 2
	if _, ok := permits["still"]; ok {
		if err = send("still", m.Measurement{Ref: "still-" + s.frames[idx].pos, Seq: 1, Interval: span, Bytes: pixels, Image: &layout, Value: graySum(s.frames[idx].gray)}); err != nil {
			return r, err
		}
	}
	var levels [2]uint64
	_, audio := permits["speech"]
	if audio {
		if mask&sound != 0 {
			pair[0], pair[1] = pair[1], pair[0]
		}
		levels, err = deliver(pair)
		if err != nil {
			return r, err
		}
	}
	for i, slot := range s.frames {
		if _, ok := permits["frames"]; ok {
			source := s.frames[i^((mask&video)>>1)]
			order, _ := strconv.ParseUint(source.pos, 10, 64)
			v := m.VideoInfo{Frame: layout, DecodeOrder: order}
			pts := m.Interval{Start: slot.pts, End: slot.pts + slot.duration}
			if err = send("frames", m.Measurement{Seq: uint64(i + 1), Ref: "frame-" + source.pos, Interval: pts, Bytes: pixels, Video: &v, Value: graySum(source.gray)}); err != nil {
				return r, err
			}
		}
		if !audio {
			continue
		}
		// The paired experiment places two decoded excerpts at actual frame PTS.
		sample := slot.pts * 16000 / int64(s.rate)
		at := m.Interval{Start: sample, End: sample + 320}
		if fault == "loss" && i == 0 {
			if _, err = w.Gap(permits["speech"], epoch, 1, at); err != nil {
				return r, err
			}
			continue
		}
		a := m.AudioInfo{Rate: 16000, Channels: 1, Frames: 320, Origin: uint64(sample), Layout: "mono"}
		if err = send("speech", m.Measurement{Seq: uint64(i + 1), Ref: fmt.Sprintf("speech-%d", i^(mask&sound)), Interval: at, Bytes: blockBytes, Audio: &a, Value: levels[i]}); err != nil {
			return r, err
		}
	}
	if _, ok := permits["caption"]; ok {
		cues := [2]string{"apart", "together"}
		if mask&text != 0 {
			cues[0], cues[1] = cues[1], cues[0]
		}
		for i, cue := range cues {
			t := m.TextInfo{UTF8: cue, Revision: uint64(i + 1), Partial: i == 0}
			if err = send("caption", m.Measurement{Seq: t.Revision, Ref: fmt.Sprintf("cue-%d", i), Interval: span, Text: &t}); err != nil {
				return r, err
			}
		}
	}
	var u m.Update
	for _, t := range tracks {
		through := span.End
		if t.Kind == m.Audio {
			through = ((span.End+int64(mapping.Error))*16000+int64(s.rate)-1)/int64(s.rate) + 320
		}
		u, err = w.Advance(permits[t.ID], epoch, through)
		if err != nil {
			return r, err
		}
	}
	if !u.Final {
		return r, errors.New("producer watermarks failed to settle")
	}
	r.guess, err = predict(u)
	r.final = time.Since(started)
	r.bytes, r.gaps, r.dropped = u.PeakBytes, u.Gaps, u.Dropped
	return r, err
}
