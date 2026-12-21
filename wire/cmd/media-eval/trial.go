package main

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/WillBeebe/fari/wire/cmd/media-eval/internal/evalpolicy"
	m "github.com/WillBeebe/fari/wire/fari4/media"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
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

type trialID struct {
	epoch, referenceSeed uint64
}

func (trial trialID) referenceStream() func() string {
	refs := rand.New(rand.NewPCG(trial.referenceSeed, 0))
	return func() string { return fmt.Sprintf("m%016x", refs.Uint64()) }
}

// Only the host knows which actual producers and clocks are present.
// The compiled conversation selects tracks, bounds, alignment and verdict.
func (trial trialID) binding(s scene, fault string) rt.Binding {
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
	b := rt.Binding{
		Scope: "experiment", Audience: "reader", Epoch: trial.epoch,
		Clock: m.Clock{ID: "pts", Num: 1, Den: s.rate}, Interval: span,
		Sources: map[string]m.Track{
			"reference": {Kind: m.Image},
			"clip":      {Kind: m.Video},
			"comlink":   {Kind: m.Audio, Clock: m.Clock{ID: "pcm", Num: 1, Den: 16000}, Mapping: &mapping},
			"prompt":    {Kind: m.Text},
		},
	}
	if fault == "overload" {
		b.MaxBytes = pixels * 3
	}
	return b
}

func watermark(b rt.Binding, t rt.Track) int64 {
	if t.Kind == m.Audio {
		margin := int64(b.Sources[t.Source].Mapping.Error)
		rate := int64(b.Clock.Den)
		return ((b.Interval.End+margin)*16000+rate-1)/rate + 320
	}
	return b.Interval.End
}

func (trial trialID) run(s scene, pair speech, mask int, fault string, single *baseline) (r result, err error) {
	started := time.Now()
	b := trial.binding(s, fault)
	contract := evalpolicy.Contract()
	if single != nil {
		return single.run(started, contract, b, trial, s, pair, mask)
	}
	session, err := evalpolicy.Open(b)
	if err != nil {
		return r, err
	}
	defer session.Cancel()
	ids := map[m.Kind]string{}
	for _, t := range contract.Tracks {
		ids[t.Kind] = t.ID
	}
	observe := func(kind m.Kind, x m.Measurement) error {
		var reply rt.Reply
		var err error
		id := ids[kind]
		if fault == "loss" && kind == m.Audio && x.Seq == 1 {
			reply, err = session.Gap(id, x.Epoch, x.Seq, x.Interval)
		} else {
			reply, err = session.Observe(id, x)
		}
		if err != nil {
			return fmt.Errorf("observe %s: %w", id, err)
		}
		if reply.Status == "preview" && r.first == 0 {
			r.preview, r.first = reply.Verdict, time.Since(started)
		}
		return nil
	}
	if err := trial.produce(s, pair, mask, b.Interval, ids, observe); err != nil {
		return r, err
	}
	var reply rt.Reply
	for _, t := range contract.Tracks {
		reply, err = session.Advance(t.ID, b.Epoch, watermark(b, t))
		if err != nil {
			return r, err
		}
	}
	if reply.Status != "final" && reply.Status != "abstain" {
		return r, errors.New("producer watermarks failed to settle")
	}
	r.guess, r.final = reply.Verdict, time.Since(started)
	r.bytes, r.gaps, r.dropped = reply.PeakBytes, reply.Gaps, reply.Dropped
	return r, nil
}

// Use the same decoded observations and verified PCM path in all arms.
func (trial trialID) produce(s scene, pair speech, mask int, span m.Interval, ids map[m.Kind]string, observe func(m.Kind, m.Measurement) error) error {
	nextRef := trial.referenceStream()
	send := func(kind m.Kind, x m.Measurement) error {
		x.Epoch = trial.epoch
		x.Ref = nextRef()
		return observe(kind, x)
	}
	layout := m.ImageInfo{Width: width, Height: height, Orientation: 1, ColorSpace: "gray8"}
	idx := (mask & image) >> 2
	if _, ok := ids[m.Image]; ok {
		if err := send(m.Image, m.Measurement{Seq: 1, Interval: span, Bytes: pixels, Image: &layout, Value: graySum(s.frames[idx].gray)}); err != nil {
			return err
		}
	}
	var levels [2]uint64
	var err error
	_, audio := ids[m.Audio]
	if audio {
		if mask&sound != 0 {
			pair[0], pair[1] = pair[1], pair[0]
		}
		levels, err = deliver(pair)
		if err != nil {
			return err
		}
	}
	for i, slot := range s.frames {
		if _, ok := ids[m.Video]; ok {
			source := s.frames[i^((mask&video)>>1)]
			order, _ := strconv.ParseUint(source.pos, 10, 64)
			v := m.VideoInfo{Frame: layout, DecodeOrder: order}
			pts := m.Interval{Start: slot.pts, End: slot.pts + slot.duration}
			if err := send(m.Video, m.Measurement{Seq: uint64(i + 1), Interval: pts, Bytes: pixels, Video: &v, Value: graySum(source.gray)}); err != nil {
				return err
			}
		}
		if !audio {
			continue
		}
		// The paired experiment places two decoded excerpts at actual frame PTS.
		sample := slot.pts * 16000 / int64(s.rate)
		at := m.Interval{Start: sample, End: sample + 320}
		a := m.AudioInfo{Rate: 16000, Channels: 1, Frames: 320, Origin: uint64(sample), Layout: "mono"}
		if err := send(m.Audio, m.Measurement{Seq: uint64(i + 1), Interval: at, Bytes: blockBytes, Audio: &a, Value: levels[i]}); err != nil {
			return err
		}
	}
	if _, ok := ids[m.Text]; ok {
		cues := [2]string{"apart", "together"}
		if mask&text != 0 {
			cues[0], cues[1] = cues[1], cues[0]
		}
		for i, cue := range cues {
			t := m.TextInfo{UTF8: cue, Revision: uint64(i + 1), Partial: i == 0}
			if err := send(m.Text, m.Measurement{Seq: t.Revision, Interval: span, Text: &t}); err != nil {
				return err
			}
		}
	}
	return nil
}
