package runtime_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/media"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
	"github.com/WillBeebe/fari/wire/million8cat"
)

// m8Actor mimics the generated Fari 5 pure actor state machine (wire/fari5/lower.go)
// so tests exercise the exact receipt, revision, status, effect, and verdict contract.
type m8Actor struct {
	epoch    uint64
	revision uint64
	receipt  uint64
	closed   bool
	decide   func([]rt.Value) string
	events   []rt.Event
}

func newM8Actor(epoch uint64, decide func([]rt.Value) string) (*m8Actor, rt.Transition) {
	a := &m8Actor{epoch: epoch, decide: decide}
	return a, a.step
}

func (a *m8Actor) step(e rt.Event) (rt.Outcome, error) {
	a.events = append(a.events, rt.Event{
		Epoch:     e.Epoch,
		Revision:  e.Revision,
		Receipt:   e.Receipt,
		Worker:    e.Worker,
		Request:   e.Request,
		Failed:    e.Failed,
		Changed:   e.Changed,
		Finished:  e.Finished,
		Cancelled: e.Cancelled,
		Valid:     e.Valid,
		Values:    slices.Clone(e.Values),
	})
	if a.closed || e.Epoch != a.epoch || e.Receipt <= a.receipt || e.Revision < a.revision {
		return rt.Outcome{Status: "late", Verdict: "abstain", Effect: "none", Receipt: a.receipt}, nil
	}
	if e.Revision == a.revision && (e.Changed || e.Finished || e.Cancelled) {
		return rt.Outcome{Status: "late", Verdict: "abstain", Effect: "none", Receipt: a.receipt}, nil
	}
	if e.Worker != 0 || e.Request != 0 || e.Failed || (e.Cancelled && e.Finished) {
		return rt.Outcome{Status: "late", Verdict: "abstain", Effect: "none", Receipt: a.receipt}, nil
	}
	a.revision = e.Revision
	a.receipt = e.Receipt
	if e.Finished || e.Cancelled {
		a.closed = true
	}
	if e.Cancelled {
		return rt.Outcome{Status: "cancelled", Verdict: "abstain", Effect: "cancel", Receipt: a.receipt}, nil
	}
	if !e.Finished && !e.Changed {
		return rt.Outcome{Status: "waiting", Verdict: "abstain", Effect: "none", Receipt: a.receipt}, nil
	}
	verdict := "abstain"
	if e.Valid && !e.Failed && a.decide != nil {
		verdict = a.decide(e.Values)
	}
	if e.Finished {
		status := "final"
		if verdict == "abstain" {
			status = "abstain"
		}
		return rt.Outcome{Status: status, Verdict: verdict, Effect: "none", Receipt: a.receipt}, nil
	}
	return rt.Outcome{Status: "preview", Verdict: verdict, Effect: "none", Receipt: a.receipt}, nil
}

func mustSchema(t *testing.T, id string) *million8cat.Schema {
	t.Helper()
	s, ok := million8cat.LookupSchema(id)
	if !ok {
		t.Fatalf("missing schema %q", id)
	}
	return s
}

func makeObsTrack(t *testing.T, id, source, clock, schemaID string, count uint64, textMaxBytes uint64) rt.ObsTrack {
	t.Helper()
	s := mustSchema(t, schemaID)
	minW, maxW := s.MinWords, s.MaxWords
	maxB := uint64(0)
	if s.TextSchema {
		if textMaxBytes == 0 {
			textMaxBytes = 256
		}
		w, err := million8cat.PaddedWindowWords(int(textMaxBytes))
		if err != nil {
			t.Fatal(err)
		}
		minW, maxW, maxB = 1, w, textMaxBytes
	}
	return rt.ObsTrack{
		ID:              id,
		Source:          source,
		Clock:           clock,
		Schema:          s.ID,
		SchemaDigest:    s.SchemaDigest,
		Domain:          s.Domain,
		Count:           count,
		MinWords:        minW,
		MaxWords:        maxW,
		MaxBytes:        maxB,
		Timing:          string(s.Timing),
		LookaheadFrames: s.LookaheadFrames,
	}
}

func makeGrant(t *testing.T, tr rt.ObsTrack, clk media.Clock, mapping *media.Mapping, recordable bool) rt.ObsTrackGrant {
	t.Helper()
	s := mustSchema(t, tr.Schema)
	pin := ""
	if s.TextSchema {
		pin = million8cat.ByteCodecPin()
	}
	return rt.ObsTrackGrant{
		ID:           tr.ID,
		Source:       tr.Source,
		Schema:       tr.Schema,
		SchemaDigest: tr.SchemaDigest,
		Timing:       tr.Timing,
		TextCodecPin: pin,
		Recordable:   recordable,
		Clock:        clk,
		Mapping:      mapping,
	}
}

func packWordsT(t *testing.T, words []million8cat.Word) []byte {
	t.Helper()
	b, err := million8cat.PackWords(words)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func packByteWindowT(t *testing.T, payload []byte) []byte {
	t.Helper()
	words, err := million8cat.EncodeByteWindow(payload)
	if err != nil {
		t.Fatal(err)
	}
	return packWordsT(t, words)
}

func packCaptionT(t *testing.T, rec million8cat.CaptionRecord) []byte {
	t.Helper()
	raw, err := million8cat.EncodeCaptionRecord(rec)
	if err != nil {
		t.Fatal(err)
	}
	return packByteWindowT(t, raw)
}

func packRawWord20(lanes [8]uint32) []byte {
	var dst [20]byte
	var acc uint32
	var n, j int
	for _, id := range lanes {
		acc = (acc << 20) | (id & 0xfffff)
		n += 20
		for n >= 8 {
			n -= 8
			dst[j] = byte(acc >> n)
			j++
		}
	}
	return dst[:]
}

func makeBandWord(bands [24]uint32) million8cat.Word {
	var w million8cat.Word
	for lane := range 8 {
		w[lane] = million8cat.ID(10000*bands[lane*3] + 100*bands[lane*3+1] + bands[lane*3+2])
	}
	return w
}

func makeTileFrame(base uint32) []million8cat.Word {
	words := make([]million8cat.Word, 144)
	for y := range 9 {
		for x := range 16 {
			idx := y*16 + x
			for lane := range 8 {
				words[idx][lane] = million8cat.ID((base + uint32(idx*100+lane)) % million8cat.Count)
			}
		}
	}
	return words
}

// buildEightDomainFixture builds a complete 8-domain Million8 contract + binding
// covering DialogueBytes1, RoutingBytes1, CaptionsBytes1, AudioCausal1, NoiseCausal1,
// VideoTiles1, Motion1, StillTiles1 with foreign audio clock mapping and both parent joins.
func buildEightDomainFixture(t *testing.T, countPaired uint64) (rt.Contract, rt.ObsBinding) {
	t.Helper()
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}
	pcm := media.Clock{ID: "pcm", Num: 1, Den: 16000}

	tDlg := makeObsTrack(t, "dlg", "src_dlg", "pts", million8cat.SchemaDialogueBytes1, 1, 128)
	tRte := makeObsTrack(t, "rte", "src_rte", "pts", million8cat.SchemaRoutingBytes1, 1, 256)
	tCap := makeObsTrack(t, "cap", "src_cap", "pts", million8cat.SchemaCaptionsBytes1, 2, 256)
	tAud := makeObsTrack(t, "aud", "src_aud", "pcm", million8cat.SchemaAudioCausal1, countPaired, 0)
	tNoi := makeObsTrack(t, "noi", "src_noi", "pcm", million8cat.SchemaNoiseCausal1, countPaired, 0)
	tVid := makeObsTrack(t, "vid", "src_vid", "pts", million8cat.SchemaVideoTiles1, countPaired, 0)
	tMot := makeObsTrack(t, "mot", "src_mot", "pts", million8cat.SchemaMotion1, countPaired, 0)
	tStl := makeObsTrack(t, "stl", "src_stl", "pts", million8cat.SchemaStillTiles1, 1, 0)

	c := rt.Contract{
		Name:       "all_eight_domains",
		Clock:      "pts",
		Audience:   "reader",
		Events:     64,
		Bytes:      65536,
		DeadlineMS: 5000,
		Mappings:   []rt.Mapping{{Clock: "pcm", MaxErrorMS: 5}},
		Observations: &rt.ObservationPlan{
			Catalog: million8cat.CatalogID,
			Tracks:  []rt.ObsTrack{tDlg, tRte, tCap, tAud, tNoi, tVid, tMot, tStl},
			Joins: []rt.ObsJoin{
				{Left: "noi", Right: "aud", Kind: "parent"},
				{Left: "mot", Right: "vid", Kind: "parent"},
			},
			Measures: []rt.ObsMeasure{
				{Name: "dlg_text", Op: "text", Track: "dlg", Index: 0, ResultKind: "text", Unit: "utf8", MaxBytes: 128},
				{Name: "route_val", Op: "route_text", Track: "rte", Index: 0, ResultKind: "text", Unit: "utf8", MaxBytes: 128},
				{Name: "cap0", Op: "text", Track: "cap", Field: "text", Index: 0, ResultKind: "text", Unit: "utf8", MaxBytes: 256},
				{Name: "cap1", Op: "text", Track: "cap", Field: "text", Index: 1, ResultKind: "text", Unit: "utf8", MaxBytes: 256},
				{Name: "aud_b5", Op: "band_bin", Track: "aud", Index: 0, Band: 5, Lane: 1, Component: 2, ResultKind: "band_bin"},
				{Name: "noi_rms", Op: "feature", Track: "noi", Field: "rms", Index: 0, Lane: 0, ResultKind: "level_code"},
				{Name: "vid_edge", Op: "tile", Track: "vid", Field: "edge", Index: 0, TileX: 7, TileY: 4, WordIndex: 4*16 + 7, Lane: 2, FlatID: (4*16+7)*8 + 2, ResultKind: "level_code"},
				{Name: "mot_moved", Op: "feature", Track: "mot", Field: "moved_fraction", Index: 0, Lane: 5, ResultKind: "level_code"},
				{Name: "stl_chroma", Op: "tile", Track: "stl", Field: "chroma", Index: 0, TileX: 15, TileY: 8, WordIndex: 143, Lane: 6, FlatID: 143*8 + 6, ResultKind: "level_code"},
			},
		},
	}

	b := rt.ObsBinding{
		Scope:    "room-m8",
		Audience: "reader",
		Epoch:    7,
		Clock:    pts,
		Interval: media.Interval{Start: 0, End: 100},
		Sources: map[string]rt.ObsTrackGrant{
			tDlg.Source: makeGrant(t, tDlg, media.Clock{}, nil, true),
			tRte.Source: makeGrant(t, tRte, pts, nil, true),
			tCap.Source: makeGrant(t, tCap, pts, nil, true),
			tAud.Source: makeGrant(t, tAud, pcm, &media.Mapping{Offset: 0, Error: 0}, true),
			tNoi.Source: makeGrant(t, tNoi, pcm, &media.Mapping{Offset: 0, Error: 0}, true),
			tVid.Source: makeGrant(t, tVid, pts, nil, true),
			tMot.Source: makeGrant(t, tMot, pts, nil, true),
			tStl.Source: makeGrant(t, tStl, pts, nil, true),
		},
	}
	return c, b
}

func TestAllEightDomainsEndToEnd(t *testing.T) {
	c, b := buildEightDomainFixture(t, 1)

	var bands [24]uint32
	for i := range bands {
		bands[i] = uint32(10 + i*3)
	}
	audWord := makeBandWord(bands)
	noiWord := million8cat.Word{123456, 200000, 300000, 400000, 500000, 600000, 700000, 800000}
	vidWords := makeTileFrame(1000)
	motWord := million8cat.Word{111111, 222222, 333333, 444444, 555555, 654321, 777777, 888888}
	stlWords := makeTileFrame(5000)

	wantValues := []rt.Value{
		{Text: "hello million8"},
		{Text: "escalate/tier2"},
		{Text: "speaker A final"},
		{Text: "speaker B final"},
		{Number: uint64(bands[5])}, // 25
		{Number: 123456},
		{Number: uint64(vidWords[4*16+7][2])}, // tile (7,4) lane 2 ("edge")
		{Number: 654321},
		{Number: uint64(stlWords[143][6])}, // tile (15,8) lane 6 ("chroma")
	}

	var gotFinal []rt.Value
	actor, step := newM8Actor(b.Epoch, func(vals []rt.Value) string {
		gotFinal = slices.Clone(vals)
		if reflect.DeepEqual(vals, wantValues) {
			return "yes"
		}
		return "no"
	})

	s, err := rt.Bind8(c, b, step)
	if err != nil {
		t.Fatalf("Bind8: %v", err)
	}
	defer s.Cancel()

	// Deliver all 8 domains (including 2 distinct captions at same interval with draft -> final).
	deliveries := []struct {
		track  string
		sample rt.ObsSample
	}{
		{"dlg", rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 5, End: 25}, PackedWords: packByteWindowT(t, []byte("hello million8")), Ref: "dlg-1"}},
		{"rte", rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 5, End: 25}, PackedWords: packByteWindowT(t, []byte(`{"route":"escalate/tier2","priority":1,"observation_only":true}`)), Ref: "rte-1"}},
		{"cap", rt.ObsSample{
			Epoch: 7, Seq: 1, Interval: media.Interval{Start: 10, End: 30},
			CueID: "cue-b", Revision: 1, Final: false,
			PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "cue-b", StartPTSNS: 10_000_000, EndPTSNS: 30_000_000, Revision: 1, Final: false, Text: "speaker B draft"}),
		}},
		{"cap", rt.ObsSample{
			Epoch: 7, Seq: 2, Interval: media.Interval{Start: 10, End: 30},
			CueID: "cue-a", Revision: 1, Final: true,
			PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "cue-a", StartPTSNS: 10_000_000, EndPTSNS: 30_000_000, Revision: 1, Final: true, Text: "speaker A final"}),
		}},
		{"aud", rt.ObsSample{
			Epoch: 7, Seq: 1, Interval: media.Interval{Start: 160, End: 672},
			CaptureID: "mic-0", SampleIndex: 1024, HasSampleIndex: true, FrameCount: 512,
			PackedWords: packWordsT(t, []million8cat.Word{audWord}),
		}},
		{"noi", rt.ObsSample{
			Epoch: 7, Seq: 1, Interval: media.Interval{Start: 160, End: 672},
			CaptureID: "mic-0", ParentPTS: 160, HasParentPTS: true, SampleIndex: 1024, HasSampleIndex: true, FrameCount: 512,
			PackedWords: packWordsT(t, []million8cat.Word{noiWord}),
		}},
		{"vid", rt.ObsSample{
			Epoch: 7, Seq: 1, Interval: media.Interval{Start: 20, End: 60},
			CaptureID: "cam-0", Discontinuity: true,
			PackedWords: packWordsT(t, vidWords),
		}},
		{"mot", rt.ObsSample{
			Epoch: 7, Seq: 1, Interval: media.Interval{Start: 20, End: 60},
			CaptureID: "cam-0", ParentPTS: 20, HasParentPTS: true, Discontinuity: true,
			PackedWords: packWordsT(t, []million8cat.Word{motWord}),
		}},
		{"stl", rt.ObsSample{
			Epoch: 7, Seq: 1, Interval: media.Interval{Start: 30, End: 31},
			PackedWords: packWordsT(t, stlWords),
		}},
	}

	var r rt.Reply
	for i, d := range deliveries {
		r, err = s.Observe8(d.track, d.sample)
		if err != nil {
			t.Fatalf("delivery %d (%s): %v", i, d.track, err)
		}
	}
	// All 8 tracks seen, cue-b is still Final=false -> preview allowed (verdict="no" while draft).
	if r.Status != "preview" || r.Verdict != "no" {
		t.Fatalf("preview with draft caption = %+v, want preview/no", r)
	}

	// Finalize cue-b -> preview now sees exact wantValues and verdict="yes".
	r, err = s.Observe8("cap", rt.ObsSample{
		Epoch: 7, Seq: 3, Interval: media.Interval{Start: 10, End: 30},
		CueID: "cue-b", Revision: 2, Final: true,
		PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "cue-b", StartPTSNS: 10_000_000, EndPTSNS: 30_000_000, Revision: 2, Final: true, Text: "speaker B final"}),
	})
	if err != nil || r.Status != "preview" || r.Verdict != "yes" {
		t.Fatalf("preview after cue-b final = %+v, %v; want preview/yes", r, err)
	}

	// Advance all 8 tracks past window end (pcm needs 100ms * 16 = 1600 ticks).
	advances := []struct {
		track   string
		through int64
	}{
		{"dlg", 100}, {"rte", 100}, {"cap", 100}, {"aud", 1600},
		{"noi", 1600}, {"vid", 100}, {"mot", 100}, {"stl", 100},
	}
	for i, a := range advances {
		r, err = s.Advance(a.track, 7, a.through)
		if err != nil {
			t.Fatalf("advance %s: %v", a.track, err)
		}
		if i < len(advances)-1 && r.Status != "waiting" {
			t.Fatalf("premature status after advancing %s: %+v", a.track, r)
		}
	}

	if r.Status != "final" || r.Verdict != "yes" || r.Gaps != 0 || r.Dropped != 0 {
		t.Fatalf("final reply = %+v, want final/yes", r)
	}
	if !reflect.DeepEqual(gotFinal, wantValues) {
		t.Fatalf("projected values =\n  %+v\nwant\n  %+v", gotFinal, wantValues)
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("Done() not closed after final")
	}
	term, ok := s.Terminal()
	if !ok || term != r {
		t.Fatalf("Terminal() = (%+v, %v), want (%+v, true)", term, ok, r)
	}
	if _, err := s.Cancel(); !errors.Is(err, media.ErrClosed) {
		t.Fatalf("Cancel after final = %v, want ErrClosed", err)
	}
	if len(actor.events) == 0 || !actor.events[len(actor.events)-1].Valid {
		t.Fatalf("final actor event missing Valid=true")
	}
}

func TestBind8Validation(t *testing.T) {
	baseC, baseB := buildEightDomainFixture(t, 1)
	_, step := newM8Actor(baseB.Epoch, func([]rt.Value) string { return "yes" })

	clone := func() (rt.Contract, rt.ObsBinding) {
		c := baseC.Clone()
		b := baseB
		b.Sources = make(map[string]rt.ObsTrackGrant, len(baseB.Sources))
		for k, v := range baseB.Sources {
			if v.Mapping != nil {
				cp := *v.Mapping
				v.Mapping = &cp
			}
			b.Sources[k] = v
		}
		return c, b
	}

	cases := []struct {
		name   string
		mutate func(*rt.Contract, *rt.ObsBinding, *rt.Transition)
		errIs  error
	}{
		{"not_million8", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) { c.Observations = nil }, media.ErrInvalid},
		{"mixed_v1_tracks", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) { c.Tracks = []rt.Track{{ID: "x"}} }, media.ErrInvalid},
		{"nil_step", func(_ *rt.Contract, _ *rt.ObsBinding, st *rt.Transition) { *st = nil }, media.ErrInvalid},
		{"zero_deadline", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) { c.DeadlineMS = 0 }, media.ErrInvalid},
		{"huge_deadline", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) { c.DeadlineMS = 86400001 }, media.ErrInvalid},
		{"audience_mismatch", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) { b.Audience = "other" }, media.ErrPermit},
		{"zero_epoch", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) { b.Epoch = 0 }, media.ErrInvalid},
		{"inverted_interval", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			b.Interval = media.Interval{Start: 10, End: 10}
		}, media.ErrInvalid},
		{"window_clock_mismatch", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) { b.Clock.ID = "wrong" }, media.ErrClock},
		{"window_clock_zero_den", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) { b.Clock.Den = 0 }, media.ErrClock},
		{"unknown_catalog", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) { c.Observations.Catalog = "unknown" }, media.ErrInvalid},
		{"missing_grant", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) { delete(b.Sources, "src_dlg") }, media.ErrPermit},
		{"grant_schema_mismatch", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_aud"]
			g.Schema = million8cat.SchemaNoiseCausal1
			b.Sources["src_aud"] = g
		}, media.ErrPermit},
		{"grant_digest_mismatch", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_vid"]
			g.SchemaDigest = strings.Repeat("0", 64)
			b.Sources["src_vid"] = g
		}, media.ErrPermit},
		{"grant_timing_mismatch", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_aud"]
			g.Timing = string(million8cat.TimingCentered)
			b.Sources["src_aud"] = g
		}, media.ErrPermit},
		{"grant_text_codec_pin_empty", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_dlg"]
			g.TextCodecPin = ""
			b.Sources["src_dlg"] = g
		}, media.ErrPermit},
		{"grant_text_codec_pin_wrong_captions", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_cap"]
			g.TextCodecPin = strings.Repeat("f", 64)
			b.Sources["src_cap"] = g
		}, media.ErrPermit},
		{"grant_text_codec_pin_wrong_routing", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_rte"]
			g.TextCodecPin = "bad"
			b.Sources["src_rte"] = g
		}, media.ErrPermit},
		{"clock_mapping_missing", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_aud"]
			g.Mapping = nil
			b.Sources["src_aud"] = g
		}, media.ErrClock},
		{"clock_mapping_error_exceeds_bound", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_aud"]
			g.Mapping = &media.Mapping{Offset: 0, Error: 6} // > 5ms on 1/1000 clock
			b.Sources["src_aud"] = g
			g2 := b.Sources["src_noi"]
			g2.Mapping = &media.Mapping{Offset: 0, Error: 6}
			b.Sources["src_noi"] = g2
		}, media.ErrClock},
		{"shared_clock_conflict", func(_ *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			g := b.Sources["src_noi"]
			g.Mapping = &media.Mapping{Offset: 1, Error: 0}
			b.Sources["src_noi"] = g
		}, media.ErrClock},
		{"recording_unrecordable_grant", func(c *rt.Contract, b *rt.ObsBinding, _ *rt.Transition) {
			c.Recording = true
			g := b.Sources["src_stl"]
			g.Recordable = false
			b.Sources["src_stl"] = g
		}, media.ErrPermit},
		{"invalid_parent_join_pair", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) {
			c.Observations.Joins = append(c.Observations.Joins, rt.ObsJoin{Left: "mot", Right: "stl", Kind: "parent"})
		}, media.ErrInvalid},
		{"bad_measure_band", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) {
			c.Observations.Measures[4].Band = 24
		}, media.ErrInvalid},
		{"bad_measure_tile_coord", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) {
			c.Observations.Measures[6].TileX = 16
		}, media.ErrInvalid},
		{"bad_measure_feature", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) {
			c.Observations.Measures[5].Field = "nonexistent"
		}, media.ErrInvalid},
		{"bad_measure_op_on_routing", func(c *rt.Contract, _ *rt.ObsBinding, _ *rt.Transition) {
			c.Observations.Measures[1].Op = "text"
		}, media.ErrInvalid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, b := clone()
			st := step
			tc.mutate(&c, &b, &st)
			_, err := rt.Bind8(c, b, st)
			if err == nil {
				t.Fatalf("Bind8 accepted invalid case %s", tc.name)
			}
			if !strings.Contains(err.Error(), "M8-BIND") {
				t.Fatalf("error %q missing M8-BIND prefix", err)
			}
			if tc.errIs != nil && !errors.Is(err, tc.errIs) {
				t.Fatalf("error %v does not wrap %v", err, tc.errIs)
			}
		})
	}
}

func TestParentJoinMatchingMismatchAndAbstention(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}

	// Subtest 1: NoiseCausal1 -> AudioCausal1 (Count=2, out-of-order arrivals + HasSampleIndex).
	t.Run("NoiseToAudio_BijectionAndMismatches", func(t *testing.T) {
		tAud := makeObsTrack(t, "aud", "src_aud", "pts", million8cat.SchemaAudioCausal1, 2, 0)
		tNoi := makeObsTrack(t, "noi", "src_noi", "pts", million8cat.SchemaNoiseCausal1, 2, 0)
		c := rt.Contract{
			Name: "noise_audio_join", Clock: "pts", Audience: "reader",
			Events: 16, Bytes: 4096, DeadlineMS: 2000,
			Observations: &rt.ObservationPlan{
				Catalog: million8cat.CatalogID,
				Tracks:  []rt.ObsTrack{tAud, tNoi},
				Joins:   []rt.ObsJoin{{Left: "noi", Right: "aud", Kind: "parent"}},
				Measures: []rt.ObsMeasure{
					{Name: "a0", Op: "band_bin", Track: "aud", Index: 0, Band: 0, ResultKind: "band_bin"},
					{Name: "a1", Op: "band_bin", Track: "aud", Index: 1, Band: 0, ResultKind: "band_bin"},
					{Name: "n0", Op: "feature", Track: "noi", Field: "rms", Index: 0, ResultKind: "level_code"},
					{Name: "n1", Op: "feature", Track: "noi", Field: "rms", Index: 1, ResultKind: "level_code"},
				},
			},
		}
		b := rt.ObsBinding{
			Scope: "s", Audience: "reader", Epoch: 1, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
			Sources: map[string]rt.ObsTrackGrant{
				tAud.Source: makeGrant(t, tAud, pts, nil, false),
				tNoi.Source: makeGrant(t, tNoi, pts, nil, false),
			},
		}

		aud0 := packWordsT(t, []million8cat.Word{makeBandWord([24]uint32{11})})
		aud1 := packWordsT(t, []million8cat.Word{makeBandWord([24]uint32{22})})
		noi0 := packWordsT(t, []million8cat.Word{{1111}})
		noi1 := packWordsT(t, []million8cat.Word{{2222}})

		runPair := func(aSamples, nSamples []rt.ObsSample) (rt.Reply, []rt.Value) {
			var got []rt.Value
			_, step := newM8Actor(1, func(v []rt.Value) string {
				got = slices.Clone(v)
				return "yes"
			})
			s, err := rt.Bind8(c, b, step)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Cancel()
			for i, a := range aSamples {
				a.Epoch, a.Seq = 1, uint64(i+1)
				if _, err := s.Observe8("aud", a); err != nil {
					t.Fatal(err)
				}
			}
			for i, n := range nSamples {
				n.Epoch, n.Seq = 1, uint64(i+1)
				if _, err := s.Observe8("noi", n); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Advance("aud", 1, 100); err != nil {
				t.Fatal(err)
			}
			r, err := s.Advance("noi", 1, 100)
			if err != nil {
				t.Fatal(err)
			}
			return r, got
		}

		// Valid bijection: audio arrives in reverse PTS order, noise arrives in forward order.
		// Parent join must align noi[0] <-> aud[0] (PTS=0 -> 11, 1111) and noi[1] <-> aud[1] (PTS=20 -> 22, 2222).
		r, vals := runPair(
			[]rt.ObsSample{
				{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: aud1},
				{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: aud0},
			},
			[]rt.ObsSample{
				{Interval: media.Interval{Start: 50, End: 60}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: noi0},
				{Interval: media.Interval{Start: 50, End: 60}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: noi1},
			},
		)
		if r.Status != "final" || r.Verdict != "yes" {
			t.Fatalf("valid parent join = %+v", r)
		}
		want := []rt.Value{{Number: 11}, {Number: 22}, {Number: 1111}, {Number: 2222}}
		if !reflect.DeepEqual(vals, want) {
			t.Fatalf("aligned values = %+v, want %+v", vals, want)
		}

		// Valid bijection with HasSampleIndex=false on both sides.
		r, _ = runPair(
			[]rt.ObsSample{
				{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", PackedWords: aud0},
				{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", PackedWords: aud1},
			},
			[]rt.ObsSample{
				{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, PackedWords: noi0},
				{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, PackedWords: noi1},
			},
		)
		if r.Status != "final" || r.Verdict != "yes" {
			t.Fatalf("valid parent join without sample index = %+v", r)
		}

		// Every mismatch/missing/ambiguous case MUST abstain!
		badCases := []struct {
			name string
			aud  []rt.ObsSample
			noi  []rt.ObsSample
		}{
			{
				name: "empty_capture_id",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "", PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "", ParentPTS: 0, HasParentPTS: true, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, PackedWords: noi1},
				},
			},
			{
				name: "capture_id_mismatch",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "micA", PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "micA", PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "micB", ParentPTS: 0, HasParentPTS: true, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "micA", ParentPTS: 20, HasParentPTS: true, PackedWords: noi1},
				},
			},
			{
				name: "missing_has_parent_pts_at_zero",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: false, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, PackedWords: noi1},
				},
			},
			{
				name: "wrong_parent_pts",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", ParentPTS: 1, HasParentPTS: true, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, PackedWords: noi1},
				},
			},
			{
				name: "has_sample_index_asymmetry",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, HasSampleIndex: false, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: noi1},
				},
			},
			{
				name: "sample_index_mismatch",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, SampleIndex: 1, HasSampleIndex: true, FrameCount: 512, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: noi1},
				},
			},
			{
				name: "frame_count_mismatch",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, SampleIndex: 0, HasSampleIndex: true, FrameCount: 256, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 20, HasParentPTS: true, SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: noi1},
				},
			},
			{
				name: "ambiguous_duplicate_parent_target",
				aud: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", PackedWords: aud0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", PackedWords: aud1},
				},
				noi: []rt.ObsSample{
					{Interval: media.Interval{Start: 0, End: 20}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, PackedWords: noi0},
					{Interval: media.Interval{Start: 20, End: 40}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, PackedWords: noi1},
				},
			},
		}

		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				r, _ := runPair(tc.aud, tc.noi)
				if r.Status != "abstain" || r.Verdict != "abstain" {
					t.Fatalf("%s: got %+v, want abstain", tc.name, r)
				}
			})
		}
	})

	// Subtest 2: Motion1 -> VideoTiles1 parent join + ambiguous parent PTS abstention.
	t.Run("MotionToVideo_BijectionAndAmbiguity", func(t *testing.T) {
		tVid := makeObsTrack(t, "vid", "src_vid", "pts", million8cat.SchemaVideoTiles1, 2, 0)
		tMot := makeObsTrack(t, "mot", "src_mot", "pts", million8cat.SchemaMotion1, 2, 0)
		c := rt.Contract{
			Name: "mot_vid_join", Clock: "pts", Audience: "reader",
			Events: 16, Bytes: 16384, DeadlineMS: 2000,
			Observations: &rt.ObservationPlan{
				Catalog: million8cat.CatalogID,
				Tracks:  []rt.ObsTrack{tVid, tMot},
				Joins:   []rt.ObsJoin{{Left: "mot", Right: "vid", Kind: "parent"}},
				Measures: []rt.ObsMeasure{
					{Name: "v0", Op: "tile", Track: "vid", Field: "shadow", Index: 0, TileX: 0, TileY: 0, ResultKind: "level_code"},
					{Name: "m0", Op: "feature", Track: "mot", Field: "mean_luma", Index: 0, ResultKind: "level_code"},
					{Name: "m1", Op: "feature", Track: "mot", Field: "mean_luma", Index: 1, ResultKind: "level_code"},
				},
			},
		}
		b := rt.ObsBinding{
			Scope: "s", Audience: "reader", Epoch: 2, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
			Sources: map[string]rt.ObsTrackGrant{
				tVid.Source: makeGrant(t, tVid, pts, nil, false),
				tMot.Source: makeGrant(t, tMot, pts, nil, false),
			},
		}
		vFrame0 := packWordsT(t, makeTileFrame(100))
		vFrame1 := packWordsT(t, makeTileFrame(200))
		m0 := packWordsT(t, []million8cat.Word{{7001}})
		m1 := packWordsT(t, []million8cat.Word{{7002}})

		// Ambiguous: two VideoTiles1 frames declare the same explicit ParentPTS=50.
		_, step := newM8Actor(2, func([]rt.Value) string { return "yes" })
		s, err := rt.Bind8(c, b, step)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cancel()
		if _, err := s.Observe8("vid", rt.ObsSample{Epoch: 2, Seq: 1, Interval: media.Interval{Start: 10, End: 20}, CaptureID: "cam", ParentPTS: 50, HasParentPTS: true, PackedWords: vFrame0}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Observe8("vid", rt.ObsSample{Epoch: 2, Seq: 2, Interval: media.Interval{Start: 20, End: 30}, CaptureID: "cam", ParentPTS: 50, HasParentPTS: true, PackedWords: vFrame1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Observe8("mot", rt.ObsSample{Epoch: 2, Seq: 1, Interval: media.Interval{Start: 10, End: 20}, CaptureID: "cam", ParentPTS: 50, HasParentPTS: true, PackedWords: m0}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Observe8("mot", rt.ObsSample{Epoch: 2, Seq: 2, Interval: media.Interval{Start: 20, End: 30}, CaptureID: "cam", ParentPTS: 50, HasParentPTS: true, PackedWords: m1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Advance("vid", 2, 100); err != nil {
			t.Fatal(err)
		}
		r, err := s.Advance("mot", 2, 100)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != "abstain" {
			t.Fatalf("ambiguous Motion->Video parent join yielded %+v, want abstain", r)
		}

		// Valid Motion->Video match with reversed arrival order.
		var got []rt.Value
		_, step2 := newM8Actor(2, func(v []rt.Value) string {
			got = slices.Clone(v)
			return "yes"
		})
		s2, err := rt.Bind8(c, b, step2)
		if err != nil {
			t.Fatal(err)
		}
		defer s2.Cancel()
		if _, err := s2.Observe8("vid", rt.ObsSample{Epoch: 2, Seq: 1, Interval: media.Interval{Start: 30, End: 50}, CaptureID: "cam", PackedWords: vFrame1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s2.Observe8("vid", rt.ObsSample{Epoch: 2, Seq: 2, Interval: media.Interval{Start: 10, End: 30}, CaptureID: "cam", PackedWords: vFrame0}); err != nil {
			t.Fatal(err)
		}
		if _, err := s2.Observe8("mot", rt.ObsSample{Epoch: 2, Seq: 1, Interval: media.Interval{Start: 30, End: 50}, CaptureID: "cam", ParentPTS: 30, HasParentPTS: true, PackedWords: m1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s2.Observe8("mot", rt.ObsSample{Epoch: 2, Seq: 2, Interval: media.Interval{Start: 10, End: 30}, CaptureID: "cam", ParentPTS: 10, HasParentPTS: true, PackedWords: m0}); err != nil {
			t.Fatal(err)
		}
		if _, err := s2.Advance("vid", 2, 100); err != nil {
			t.Fatal(err)
		}
		r2, err := s2.Advance("mot", 2, 100)
		if err != nil {
			t.Fatal(err)
		}
		if r2.Status != "final" || r2.Verdict != "yes" || got[0].Number != 100 || got[1].Number != 7001 || got[2].Number != 7002 {
			t.Fatalf("valid Motion->Video = %+v, values=%+v", r2, got)
		}
	})
}

func TestCaptionsCueIDSupersessionAndFinality(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}
	tCap := makeObsTrack(t, "cap", "src_cap", "pts", million8cat.SchemaCaptionsBytes1, 2, 256)
	c := rt.Contract{
		Name: "captions_two_cues", Clock: "pts", Audience: "reader",
		Events: 8, Bytes: 8192, DeadlineMS: 2000,
		Observations: &rt.ObservationPlan{
			Catalog: million8cat.CatalogID,
			Tracks:  []rt.ObsTrack{tCap},
			Measures: []rt.ObsMeasure{
				{Name: "c0", Op: "text", Track: "cap", Field: "text", Index: 0, ResultKind: "text", MaxBytes: 256},
				{Name: "c1", Op: "text", Track: "cap", Field: "text", Index: 1, ResultKind: "text", MaxBytes: 256},
			},
		},
	}
	b := rt.ObsBinding{
		Scope: "s", Audience: "reader", Epoch: 3, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
		Sources: map[string]rt.ObsTrackGrant{tCap.Source: makeGrant(t, tCap, pts, nil, false)},
	}

	makeCue := func(seq uint64, cueID string, rev uint64, final bool, text string) rt.ObsSample {
		return rt.ObsSample{
			Epoch: 3, Seq: seq, Interval: media.Interval{Start: 10, End: 40},
			CueID: cueID, Revision: rev, Final: final,
			PackedWords: packCaptionT(t, million8cat.CaptionRecord{
				CueID: cueID, StartPTSNS: 10_000_000, EndPTSNS: 40_000_000,
				Revision: rev, Final: final, Text: text,
			}),
		}
	}

	// Branch A: two distinct CueIDs at same interval; one stays Final=false -> preview works, finalization abstains!
	var previewSeen []rt.Value
	_, stepA := newM8Actor(3, func(v []rt.Value) string {
		previewSeen = slices.Clone(v)
		return "yes"
	})
	sA, err := rt.Bind8(c, b, stepA)
	if err != nil {
		t.Fatal(err)
	}
	defer sA.Cancel()

	// Deliver cue-z first, then cue-a at the EXACT SAME interval [10, 40).
	r, err := sA.Observe8("cap", makeCue(1, "cue-z", 1, false, "z-draft"))
	if err != nil || r.Status != "preview" || r.Verdict != "abstain" {
		t.Fatalf("after 1 of 2 cues = %+v, %v", r, err)
	}
	r, err = sA.Observe8("cap", makeCue(2, "cue-a", 1, false, "a-draft"))
	if err != nil || r.Status != "preview" || r.Verdict != "yes" {
		t.Fatalf("preview with 2 non-final cues at same interval = %+v, %v", r, err)
	}
	if previewSeen[0].Text != "a-draft" || previewSeen[1].Text != "z-draft" {
		t.Fatalf("unexpected deterministic ordering = %+v", previewSeen)
	}

	// Non-increasing revision rejected without consuming seq 3.
	if _, err := sA.Observe8("cap", makeCue(3, "cue-a", 1, true, "dup-rev")); !errors.Is(err, media.ErrSuperseded) {
		t.Fatalf("same revision err = %v, want ErrSuperseded", err)
	}
	if _, err := sA.Observe8("cap", makeCue(3, "cue-a", 0, true, "lower-rev")); !errors.Is(err, media.ErrSuperseded) {
		t.Fatalf("lower revision err = %v, want ErrSuperseded", err)
	}

	// Envelope mismatch rejected without consuming seq 3.
	badEnv := makeCue(3, "cue-a", 2, true, "ok")
	badEnv.CueID = "wrong-cue"
	if _, err := sA.Observe8("cap", badEnv); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("mismatched CueID err = %v, want ErrInvalid", err)
	}

	// Finalize cue-a (rev 2, Final=true); cue-z remains Final=false.
	r, err = sA.Observe8("cap", makeCue(3, "cue-a", 2, true, "a-final"))
	if err != nil || r.Status != "preview" || r.Verdict != "yes" {
		t.Fatalf("update cue-a to final = %+v, %v", r, err)
	}
	if previewSeen[0].Text != "a-final" || previewSeen[1].Text != "z-draft" {
		t.Fatalf("after superseding cue-a = %+v", previewSeen)
	}

	// Post-Final update to cue-a MUST be rejected even with strictly higher revision!
	if _, err := sA.Observe8("cap", makeCue(4, "cue-a", 3, true, "post-final")); !errors.Is(err, media.ErrSuperseded) {
		t.Fatalf("post-Final update err = %v, want ErrSuperseded", err)
	}

	// Advance while cue-z is still Final=false -> MUST abstain!
	r, err = sA.Advance("cap", 3, 100)
	if err != nil || r.Status != "abstain" || r.Verdict != "abstain" {
		t.Fatalf("finalization with non-final cue = %+v, %v; want abstain", r, err)
	}

	// Branch B: both cues finalized -> settles cleanly as "final" with exact values.
	var finalSeen []rt.Value
	_, stepB := newM8Actor(3, func(v []rt.Value) string {
		finalSeen = slices.Clone(v)
		return "yes"
	})
	sB, err := rt.Bind8(c, b, stepB)
	if err != nil {
		t.Fatal(err)
	}
	defer sB.Cancel()
	for _, sample := range []rt.ObsSample{
		makeCue(1, "cue-z", 0, false, "z-rev0"),
		makeCue(2, "cue-a", 1, false, "a-rev1"),
		makeCue(3, "cue-z", 1, true, "z-final"),
		makeCue(4, "cue-a", 2, true, "a-final"),
	} {
		if _, err := sB.Observe8("cap", sample); err != nil {
			t.Fatal(err)
		}
	}
	r, err = sB.Advance("cap", 3, 100)
	if err != nil || r.Status != "final" || r.Verdict != "yes" {
		t.Fatalf("finalization with both cues final = %+v, %v", r, err)
	}
	if finalSeen[0].Text != "a-final" || finalSeen[1].Text != "z-final" {
		t.Fatalf("final caption values = %+v", finalSeen)
	}
}

func TestAtomic144TileFrameValidation(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}
	for _, schemaID := range []string{million8cat.SchemaVideoTiles1, million8cat.SchemaStillTiles1} {
		t.Run(schemaID, func(t *testing.T) {
			tr := makeObsTrack(t, "tiles", "src_tiles", "pts", schemaID, 1, 0)
			c := rt.Contract{
				Name: "tile_check", Clock: "pts", Audience: "reader",
				Events: 4, Bytes: 8192, DeadlineMS: 2000,
				Observations: &rt.ObservationPlan{
					Catalog: million8cat.CatalogID,
					Tracks:  []rt.ObsTrack{tr},
					Measures: []rt.ObsMeasure{
						{Name: "t00", Op: "tile", Track: "tiles", Field: "shadow", Index: 0, TileX: 0, TileY: 0, ResultKind: "level_code"},
					},
				},
			}
			b := rt.ObsBinding{
				Scope: "s", Audience: "reader", Epoch: 1, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
				Sources: map[string]rt.ObsTrackGrant{tr.Source: makeGrant(t, tr, pts, nil, false)},
			}

			var gotVal uint64
			_, step := newM8Actor(1, func(v []rt.Value) string {
				gotVal = v[0].Number
				return "yes"
			})
			s, err := rt.Bind8(c, b, step)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Cancel()

			// Wrong lengths: empty, non-multiple of 20, 1 word, 72 words (half-frame), 143 words, 145 words.
			for _, badLen := range []int{0, 19, 20, 72 * 20, 143 * 20, 2879, 2881, 145 * 20} {
				_, err := s.Observe8("tiles", rt.ObsSample{
					Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10},
					PackedWords: make([]byte, badLen),
				})
				if !errors.Is(err, media.ErrInvalid) {
					t.Fatalf("len=%d: err = %v, want ErrInvalid", badLen, err)
				}
			}

			// Reserved glyph ID >= 1,000,000 in UNUSED tile 143 lane 7 (measure only reads tile 0 lane 0!).
			corrupt := packWordsT(t, makeTileFrame(10))
			badWord := packRawWord20([8]uint32{0, 0, 0, 0, 0, 0, 0, million8cat.Count})
			copy(corrupt[143*20:144*20], badWord)
			if _, err := s.Observe8("tiles", rt.ObsSample{
				Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10},
				PackedWords: corrupt,
			}); !errors.Is(err, media.ErrInvalid) {
				t.Fatalf("reserved glyph in unused tile 143: err = %v, want ErrInvalid", err)
			}

			// Reserved glyph ID 0xfffff (1,048,575) in unused lane 1 of tile 0.
			corrupt2 := packWordsT(t, makeTileFrame(10))
			copy(corrupt2[0:20], packRawWord20([8]uint32{42, 0xfffff, 0, 0, 0, 0, 0, 0}))
			if _, err := s.Observe8("tiles", rt.ObsSample{
				Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10},
				PackedWords: corrupt2,
			}); !errors.Is(err, media.ErrInvalid) {
				t.Fatalf("reserved glyph in unused lane 1: err = %v, want ErrInvalid", err)
			}

			// Recovery check: prior invalid frames left seq=1 unconsumed and state clean!
			goodWords := makeTileFrame(555)
			packed := packWordsT(t, goodWords)
			r, err := s.Observe8("tiles", rt.ObsSample{
				Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10},
				PackedWords: packed,
			})
			if err != nil || r.Status != "preview" {
				t.Fatalf("recovery valid 144-tile frame = %+v, %v", r, err)
			}
			// Mutating caller's PackedWords slice after Observe8 must not affect retained data.
			for i := range packed {
				packed[i] = 0xff
			}
			r, err = s.Advance("tiles", 1, 100)
			if err != nil || r.Status != "final" || r.Verdict != "yes" || gotVal != 555 || r.PeakBytes != 2880 {
				t.Fatalf("final = %+v, %v, gotVal=%d", r, err, gotVal)
			}
		})
	}
}

func TestAllZeroWordIsNotGap(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}
	tDlg := makeObsTrack(t, "dlg", "src_dlg", "pts", million8cat.SchemaDialogueBytes1, 1, 64)
	tAud := makeObsTrack(t, "aud", "src_aud", "pts", million8cat.SchemaAudioCausal1, 1, 0)
	tNoi := makeObsTrack(t, "noi", "src_noi", "pts", million8cat.SchemaNoiseCausal1, 1, 0)
	tVid := makeObsTrack(t, "vid", "src_vid", "pts", million8cat.SchemaVideoTiles1, 1, 0)
	tMot := makeObsTrack(t, "mot", "src_mot", "pts", million8cat.SchemaMotion1, 1, 0)
	tStl := makeObsTrack(t, "stl", "src_stl", "pts", million8cat.SchemaStillTiles1, 1, 0)

	c := rt.Contract{
		Name: "all_zero", Clock: "pts", Audience: "reader",
		Events: 16, Bytes: 16384, DeadlineMS: 2000,
		Observations: &rt.ObservationPlan{
			Catalog: million8cat.CatalogID,
			Tracks:  []rt.ObsTrack{tDlg, tAud, tNoi, tVid, tMot, tStl},
			Joins: []rt.ObsJoin{
				{Left: "noi", Right: "aud", Kind: "parent"},
				{Left: "mot", Right: "vid", Kind: "parent"},
			},
			Measures: []rt.ObsMeasure{
				{Name: "d", Op: "text", Track: "dlg", Index: 0, ResultKind: "text"},
				{Name: "a", Op: "band_bin", Track: "aud", Index: 0, Band: 0, ResultKind: "band_bin"},
				{Name: "n", Op: "feature", Track: "noi", Field: "rms", Index: 0, ResultKind: "level_code"},
				{Name: "v", Op: "tile", Track: "vid", Field: "shadow", Index: 0, TileX: 0, TileY: 0, ResultKind: "level_code"},
				{Name: "m", Op: "feature", Track: "mot", Field: "mean_luma", Index: 0, ResultKind: "level_code"},
				{Name: "s", Op: "tile", Track: "stl", Field: "motion", Index: 0, TileX: 15, TileY: 8, ResultKind: "level_code"},
			},
		},
	}
	b := rt.ObsBinding{
		Scope: "s", Audience: "reader", Epoch: 5, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
		Sources: map[string]rt.ObsTrackGrant{
			tDlg.Source: makeGrant(t, tDlg, pts, nil, false),
			tAud.Source: makeGrant(t, tAud, pts, nil, false),
			tNoi.Source: makeGrant(t, tNoi, pts, nil, false),
			tVid.Source: makeGrant(t, tVid, pts, nil, false),
			tMot.Source: makeGrant(t, tMot, pts, nil, false),
			tStl.Source: makeGrant(t, tStl, pts, nil, false),
		},
	}

	var gotVals []rt.Value
	_, step := newM8Actor(5, func(v []rt.Value) string {
		gotVals = slices.Clone(v)
		return "yes"
	})
	s, err := rt.Bind8(c, b, step)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cancel()

	zero1 := make([]byte, 20)
	zero144 := make([]byte, 2880)
	for _, d := range []struct {
		tr string
		sm rt.ObsSample
	}{
		{"dlg", rt.ObsSample{Epoch: 5, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: zero1}},
		{"aud", rt.ObsSample{Epoch: 5, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, CaptureID: "m", PackedWords: zero1}},
		{"noi", rt.ObsSample{Epoch: 5, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, CaptureID: "m", ParentPTS: 0, HasParentPTS: true, PackedWords: zero1}},
		{"vid", rt.ObsSample{Epoch: 5, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, CaptureID: "v", PackedWords: zero144}},
		{"mot", rt.ObsSample{Epoch: 5, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, CaptureID: "v", ParentPTS: 0, HasParentPTS: true, PackedWords: zero1}},
		{"stl", rt.ObsSample{Epoch: 5, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: zero144}},
	} {
		if _, err := s.Observe8(d.tr, d.sm); err != nil {
			t.Fatalf("all-zero observe %s: %v", d.tr, err)
		}
	}
	var r rt.Reply
	for _, id := range []string{"dlg", "aud", "noi", "vid", "mot", "stl"} {
		r, err = s.Advance(id, 5, 100)
		if err != nil {
			t.Fatal(err)
		}
	}
	if r.Status != "final" || r.Verdict != "yes" || r.Gaps != 0 || r.Dropped != 0 {
		t.Fatalf("all-zero words treated as gap: %+v", r)
	}
	want := []rt.Value{{Text: ""}, {Number: 0}, {Number: 0}, {Number: 0}, {Number: 0}, {Number: 0}}
	if !reflect.DeepEqual(gotVals, want) {
		t.Fatalf("all-zero values = %+v, want %+v", gotVals, want)
	}

	// Contrast: explicit Gap forces Gaps=1 and Abstain!
	_, stepGap := newM8Actor(5, func([]rt.Value) string { return "yes" })
	sg, err := rt.Bind8(c, b, stepGap)
	if err != nil {
		t.Fatal(err)
	}
	defer sg.Cancel()
	if _, err := sg.Gap("dlg", 5, 1, media.Interval{Start: 0, End: 10}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"dlg", "aud", "noi", "vid", "mot", "stl"} {
		r, err = sg.Advance(id, 5, 100)
		if err != nil {
			t.Fatal(err)
		}
	}
	if r.Status != "abstain" || r.Gaps != 1 {
		t.Fatalf("explicit Gap = %+v, want abstain with Gaps=1", r)
	}
}

func TestObserve8ValidationQuotasAndRecording(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}
	tDlg := makeObsTrack(t, "dlg", "src_dlg", "pts", million8cat.SchemaDialogueBytes1, 1, 10)
	tRte := makeObsTrack(t, "rte", "src_rte", "pts", million8cat.SchemaRoutingBytes1, 1, 64)

	c := rt.Contract{
		Name: "quota_test", Clock: "pts", Audience: "reader",
		Events: 2, Bytes: 40, DeadlineMS: 2000, Recording: true,
		Observations: &rt.ObservationPlan{
			Catalog: million8cat.CatalogID,
			Tracks:  []rt.ObsTrack{tDlg, tRte},
			Measures: []rt.ObsMeasure{
				{Name: "d", Op: "text", Track: "dlg", Index: 0, ResultKind: "text"},
				{Name: "r", Op: "route_text", Track: "rte", Index: 0, ResultKind: "text"},
			},
		},
	}
	b := rt.ObsBinding{
		Scope: "s", Audience: "reader", Epoch: 9, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
		Sources: map[string]rt.ObsTrackGrant{
			tDlg.Source: makeGrant(t, tDlg, pts, nil, true),
			tRte.Source: makeGrant(t, tRte, pts, nil, true),
		},
	}

	_, step := newM8Actor(9, func([]rt.Value) string { return "yes" })
	s, err := rt.Bind8(c, b, step)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cancel()

	// Unknown track, bad epoch, seq 0, seq MaxUint64, outside window, invalid UTF-8, >MaxBytes, bad Routing JSON.
	if _, err := s.Observe8("unknown", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: make([]byte, 20)}); !errors.Is(err, media.ErrPermit) {
		t.Fatalf("unknown track: %v", err)
	}
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 8, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: make([]byte, 20)}); !errors.Is(err, media.ErrEpoch) {
		t.Fatalf("wrong epoch: %v", err)
	}
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: 0, Interval: media.Interval{Start: 0, End: 10}, PackedWords: make([]byte, 20)}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("seq 0: %v", err)
	}
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: math.MaxUint64, Interval: media.Interval{Start: 0, End: 10}, PackedWords: make([]byte, 20)}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("seq MaxUint64: %v", err)
	}
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 100, End: 110}, PackedWords: make([]byte, 20)}); !errors.Is(err, media.ErrOutside) {
		t.Fatalf("outside window: %v", err)
	}
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte{0xff, 0xfe})}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("invalid utf8: %v", err)
	}
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte("0123456789X"))}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("exceeds track MaxBytes: %v", err)
	}
	if _, err := s.Observe8("rte", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte(`{"route":"ok","observation_only":false}`))}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("invalid routing JSON: %v", err)
	}

	// Valid first sample on dlg (20 bytes used of 40).
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte("hello"))}); err != nil {
		t.Fatal(err)
	}
	// Duplicate seq rejected.
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte("hello"))}); !errors.Is(err, media.ErrDuplicate) {
		t.Fatalf("duplicate seq: %v", err)
	}

	// Recording mode: skipping seq 1 on rte -> ErrSequence.
	skipped := rt.ObsSample{Epoch: 9, Seq: 2, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte(`{"route":"a"}`))}
	if _, err := s.Observe8("rte", skipped); !errors.Is(err, media.ErrSequence) {
		t.Fatalf("recording skipped seq: %v", err)
	}
	// Recording mode: byte quota exceeded on rte seq 1 (needs 40 bytes -> 20+40=60 > 40) -> ErrBackpressure!
	bigRte := rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte(`{"route":"long-route-name"}`))}
	if _, err := s.Observe8("rte", bigRte); !errors.Is(err, media.ErrBackpressure) {
		t.Fatalf("recording byte quota overflow: %v", err)
	}
	// Retrying seq 1 with a different payload -> ErrRetryMismatch!
	altRte := rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte(`{"route":"x"}`))}
	if _, err := s.Observe8("rte", altRte); !errors.Is(err, media.ErrRetryMismatch) {
		t.Fatalf("recording retry mismatch: %v", err)
	}
	// Advance blocked until refused sequence is resolved via Gap!
	if _, err := s.Advance("rte", 9, 100); !errors.Is(err, media.ErrBackpressure) {
		t.Fatalf("advance during backpressure: %v", err)
	}
	// Resolve seq 1 and seq 2 with explicit Gaps, then advance -> settles as abstain with Gaps=2.
	if _, err := s.Gap("rte", 9, 1, media.Interval{Start: 0, End: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Gap("rte", 9, 2, media.Interval{Start: 0, End: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Advance("dlg", 9, 100); err != nil {
		t.Fatal(err)
	}
	r, err := s.Advance("rte", 9, 100)
	if err != nil || r.Status != "abstain" || r.Gaps != 2 {
		t.Fatalf("final after recording gaps = %+v, %v", r, err)
	}

	// Non-recording mode: byte quota overflow drops (Dropped=1, Gaps=1) and settles as abstain.
	cLive := c.Clone()
	cLive.Recording = false
	_, stepLive := newM8Actor(9, func([]rt.Value) string { return "yes" })
	sLive, err := rt.Bind8(cLive, b, stepLive)
	if err != nil {
		t.Fatal(err)
	}
	defer sLive.Cancel()
	if _, err := sLive.Observe8("dlg", rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packByteWindowT(t, []byte("hello"))}); err != nil {
		t.Fatal(err)
	}
	rDrop, err := sLive.Observe8("rte", bigRte)
	if err != nil || rDrop.Dropped != 1 || rDrop.Gaps != 1 || rDrop.PeakBytes != 20 {
		t.Fatalf("non-recording drop = %+v, %v", rDrop, err)
	}
	if _, err := sLive.Advance("dlg", 9, 100); err != nil {
		t.Fatal(err)
	}
	rFinal, err := sLive.Advance("rte", 9, 100)
	if err != nil || rFinal.Status != "abstain" || rFinal.Dropped != 1 || rFinal.Gaps != 1 {
		t.Fatalf("non-recording final after drop = %+v, %v", rFinal, err)
	}
}

func TestReplay8JSONTrace(t *testing.T) {
	c, b := buildEightDomainFixture(t, 1)

	var bands [24]uint32
	bands[5] = 77
	vidWords := makeTileFrame(200)
	stlWords := makeTileFrame(900)

	traceObj := struct {
		Binding rt.ObsBinding
		Events  []rt.Replay8Event
	}{
		Binding: b,
		Events: []rt.Replay8Event{
			{Op: "observe8", Track: "dlg", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 20}, PackedWords: packByteWindowT(t, []byte("replay-hi"))}},
			{Op: "observe8", Track: "rte", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 20}, PackedWords: packByteWindowT(t, []byte(`{"route":"fast","observation_only":true}`))}},
			{Op: "observe8", Track: "cap", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 5, End: 25}, CueID: "c1", Revision: 1, Final: false, PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "c1", StartPTSNS: 5_000_000, EndPTSNS: 25_000_000, Revision: 1, Final: false, Text: "draft1"})}},
			{Op: "observe8", Track: "cap", Sample: &rt.ObsSample{Epoch: 7, Seq: 2, Interval: media.Interval{Start: 5, End: 25}, CueID: "c2", Revision: 1, Final: true, PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "c2", StartPTSNS: 5_000_000, EndPTSNS: 25_000_000, Revision: 1, Final: true, Text: "final2"})}},
			{Op: "observe8", Track: "cap", Sample: &rt.ObsSample{Epoch: 7, Seq: 3, Interval: media.Interval{Start: 5, End: 25}, CueID: "c1", Revision: 2, Final: true, PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "c1", StartPTSNS: 5_000_000, EndPTSNS: 25_000_000, Revision: 2, Final: true, Text: "final1"})}},
			{Op: "observe8", Track: "aud", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 320}, CaptureID: "mic", SampleIndex: 0, HasSampleIndex: true, FrameCount: 320, PackedWords: packWordsT(t, []million8cat.Word{makeBandWord(bands)})}},
			{Op: "observe8", Track: "noi", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 320}, CaptureID: "mic", ParentPTS: 0, HasParentPTS: true, SampleIndex: 0, HasSampleIndex: true, FrameCount: 320, PackedWords: packWordsT(t, []million8cat.Word{{4242}})}},
			{Op: "observe8", Track: "vid", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 40}, CaptureID: "cam", PackedWords: packWordsT(t, vidWords)}},
			{Op: "observe8", Track: "mot", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 40}, CaptureID: "cam", ParentPTS: 0, HasParentPTS: true, PackedWords: packWordsT(t, []million8cat.Word{{0, 0, 0, 0, 0, 8888, 0, 0}})}},
			{Op: "observe8", Track: "stl", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: packWordsT(t, stlWords)}},
			{Op: "advance", Track: "dlg", Epoch: 7, Through: 100, ElapsedMS: 10},
			{Op: "advance", Track: "rte", Epoch: 7, Through: 100, ElapsedMS: 10},
			{Op: "advance", Track: "cap", Epoch: 7, Through: 100, ElapsedMS: 10},
			{Op: "advance", Track: "aud", Epoch: 7, Through: 1600, ElapsedMS: 10},
			{Op: "advance", Track: "noi", Epoch: 7, Through: 1600, ElapsedMS: 10},
			{Op: "advance", Track: "vid", Epoch: 7, Through: 100, ElapsedMS: 10},
			{Op: "advance", Track: "mot", Epoch: 7, Through: 100, ElapsedMS: 10},
			{Op: "advance", Track: "stl", Epoch: 7, Through: 100, ElapsedMS: 20},
		},
	}

	raw, err := json.Marshal(traceObj)
	if err != nil {
		t.Fatal(err)
	}

	openFn := func(binding rt.ObsBinding) (*rt.ObsSession, error) {
		_, step := newM8Actor(binding.Epoch, func(v []rt.Value) string {
			if v[0].Text == "replay-hi" && v[1].Text == "fast" && v[2].Text == "final1" && v[3].Text == "final2" && v[4].Number == 77 && v[5].Number == 4242 && v[7].Number == 8888 {
				return "yes"
			}
			return "no"
		})
		return rt.Bind8(c, binding, step)
	}

	var out bytes.Buffer
	if err := rt.Replay8(bytes.NewReader(raw), &out, openFn); err != nil {
		t.Fatalf("Replay8 valid 8-domain trace: %v", err)
	}
	if !strings.Contains(out.String(), `"Status":"final","Verdict":"yes"`) {
		t.Fatalf("Replay8 output missing final/yes:\n%s", out.String())
	}

	// Virtual deadline test: wall-clock sleep exceeds 1ms deadline, yet ElapsedMS=0 succeeds while ElapsedMS=1 cancels.
	cShort := c.Clone()
	cShort.DeadlineMS = 1
	openShort := func(binding rt.ObsBinding) (*rt.ObsSession, error) {
		_, step := newM8Actor(binding.Epoch, func([]rt.Value) string { return "yes" })
		s, err := rt.Bind8(cShort, binding, step)
		time.Sleep(5 * time.Millisecond)
		return s, err
	}
	cancelTrace := traceObj
	cancelTrace.Events = []rt.Replay8Event{
		{Op: "observe8", Track: "dlg", ElapsedMS: 0, Sample: traceObj.Events[0].Sample},
		{Op: "advance", Track: "dlg", Epoch: 7, Through: 100, ElapsedMS: 1}, // triggers virtual deadline -> cancel
	}
	cancelRaw, _ := json.Marshal(cancelTrace)
	out.Reset()
	if err := rt.Replay8(bytes.NewReader(cancelRaw), &out, openShort); err != nil {
		t.Fatalf("Replay8 virtual deadline cancel: %v", err)
	}
	if !strings.Contains(out.String(), `"Status":"cancelled"`) {
		t.Fatalf("expected cancelled reply, got:\n%s", out.String())
	}

	// Gap trace via Replay8 -> settles as abstain.
	gapTrace := traceObj
	gapTrace.Events = []rt.Replay8Event{
		{Op: "gap", Track: "dlg", Epoch: 7, Seq: 1, Interval: media.Interval{Start: 0, End: 10}},
		{Op: "advance", Track: "dlg", Epoch: 7, Through: 100},
		{Op: "advance", Track: "rte", Epoch: 7, Through: 100},
		{Op: "advance", Track: "cap", Epoch: 7, Through: 100},
		{Op: "advance", Track: "aud", Epoch: 7, Through: 1600},
		{Op: "advance", Track: "noi", Epoch: 7, Through: 1600},
		{Op: "advance", Track: "vid", Epoch: 7, Through: 100},
		{Op: "advance", Track: "mot", Epoch: 7, Through: 100},
		{Op: "advance", Track: "stl", Epoch: 7, Through: 100},
	}
	gapRaw, _ := json.Marshal(gapTrace)
	out.Reset()
	if err := rt.Replay8(bytes.NewReader(gapRaw), &out, openFn); err != nil {
		t.Fatalf("Replay8 gap trace: %v", err)
	}
	if !strings.Contains(out.String(), `"Status":"abstain","Verdict":"abstain"`) {
		t.Fatalf("expected abstain reply, got:\n%s", out.String())
	}

	// Reject malformed traces: empty, trailing JSON, unknown field, wrong op, backwards time, missing Sample, unfinished.
	badInputs := [][]byte{
		nil,
		append(bytes.Clone(raw), raw...),
		bytes.Replace(raw, []byte(`"observe8"`), []byte(`"observe"`), 1),
		[]byte(`{"Binding":{"Scope":"s","replay":true},"Events":[]}`),
	}
	backwards := traceObj
	backwards.Events = []rt.Replay8Event{
		{Op: "advance", Track: "dlg", Epoch: 7, Through: 10, ElapsedMS: 5},
		{Op: "cancel", ElapsedMS: 4},
	}
	bwRaw, _ := json.Marshal(backwards)
	badInputs = append(badInputs, bwRaw)

	missingSample := traceObj
	missingSample.Events = []rt.Replay8Event{{Op: "observe8", Track: "dlg"}}
	msRaw, _ := json.Marshal(missingSample)
	badInputs = append(badInputs, msRaw)

	unfinished := traceObj
	unfinished.Events = []rt.Replay8Event{traceObj.Events[0]}
	ufRaw, _ := json.Marshal(unfinished)
	badInputs = append(badInputs, ufRaw)

	for i, bad := range badInputs {
		out.Reset()
		if err := rt.Replay8(bytes.NewReader(bad), &out, openFn); err == nil {
			t.Errorf("Replay8 accepted invalid trace #%d", i)
		}
	}
}

func TestConcurrentAndInterleavedOrderInvariance(t *testing.T) {
	c, b := buildEightDomainFixture(t, 2)
	// Add measures for index 1 of paired tracks too so both frames of every paired channel are verified!
	c.Observations.Measures = append(c.Observations.Measures,
		rt.ObsMeasure{Name: "aud_b12_1", Op: "band_bin", Track: "aud", Index: 1, Band: 12, ResultKind: "band_bin"},
		rt.ObsMeasure{Name: "noi_peak_1", Op: "feature", Track: "noi", Field: "peak", Index: 1, ResultKind: "level_code"},
		rt.ObsMeasure{Name: "vid_tex_1", Op: "tile", Track: "vid", Field: "texture", Index: 1, TileX: 1, TileY: 2, ResultKind: "level_code"},
		rt.ObsMeasure{Name: "mot_pos_1", Op: "feature", Track: "mot", Field: "positive_diff", Index: 1, ResultKind: "level_code"},
	)

	var bands0, bands1 [24]uint32
	bands0[5] = 31
	bands1[12] = 64
	vid0 := makeTileFrame(100)
	vid1 := makeTileFrame(2000)
	stl0 := makeTileFrame(9000)

	type trackScript struct {
		track   string
		through int64
		samples []rt.ObsSample
	}
	scripts := []trackScript{
		{
			track: "dlg", through: 100,
			samples: []rt.ObsSample{{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 10, End: 20}, PackedWords: packByteWindowT(t, []byte("invariant-dlg"))}},
		},
		{
			track: "rte", through: 100,
			samples: []rt.ObsSample{{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 10, End: 20}, PackedWords: packByteWindowT(t, []byte(`{"route":"route/stable","observation_only":true}`))}},
		},
		{
			track: "cap", through: 100,
			samples: []rt.ObsSample{
				{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 15, End: 35}, CueID: "cue-2", Revision: 1, Final: false, PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "cue-2", StartPTSNS: 15_000_000, EndPTSNS: 35_000_000, Revision: 1, Final: false, Text: "d2"})},
				{Epoch: 7, Seq: 2, Interval: media.Interval{Start: 15, End: 35}, CueID: "cue-1", Revision: 1, Final: true, PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "cue-1", StartPTSNS: 15_000_000, EndPTSNS: 35_000_000, Revision: 1, Final: true, Text: "f1"})},
				{Epoch: 7, Seq: 3, Interval: media.Interval{Start: 15, End: 35}, CueID: "cue-2", Revision: 2, Final: true, PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "cue-2", StartPTSNS: 15_000_000, EndPTSNS: 35_000_000, Revision: 2, Final: true, Text: "f2"})},
			},
		},
		{
			track: "aud", through: 1600,
			// Intentionally deliver frame 1 (PTS 640) BEFORE frame 0 (PTS 160) to verify PTS sort invariance!
			samples: []rt.ObsSample{
				{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 640, End: 960}, CaptureID: "mic", SampleIndex: 640, HasSampleIndex: true, FrameCount: 320, PackedWords: packWordsT(t, []million8cat.Word{makeBandWord(bands1)})},
				{Epoch: 7, Seq: 2, Interval: media.Interval{Start: 160, End: 480}, CaptureID: "mic", SampleIndex: 160, HasSampleIndex: true, FrameCount: 320, PackedWords: packWordsT(t, []million8cat.Word{makeBandWord(bands0)})},
			},
		},
		{
			track: "noi", through: 1600,
			// Forward order on Noise while Audio is reversed -> parent join aligns them!
			samples: []rt.ObsSample{
				{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 160, End: 480}, CaptureID: "mic", ParentPTS: 160, HasParentPTS: true, SampleIndex: 160, HasSampleIndex: true, FrameCount: 320, PackedWords: packWordsT(t, []million8cat.Word{{10101, 20202}})},
				{Epoch: 7, Seq: 2, Interval: media.Interval{Start: 640, End: 960}, CaptureID: "mic", ParentPTS: 640, HasParentPTS: true, SampleIndex: 640, HasSampleIndex: true, FrameCount: 320, PackedWords: packWordsT(t, []million8cat.Word{{30303, 40404}})},
			},
		},
		{
			track: "vid", through: 100,
			samples: []rt.ObsSample{
				{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 50, End: 80}, CaptureID: "cam", PackedWords: packWordsT(t, vid1)},
				{Epoch: 7, Seq: 2, Interval: media.Interval{Start: 10, End: 40}, CaptureID: "cam", PackedWords: packWordsT(t, vid0)},
			},
		},
		{
			track: "mot", through: 100,
			samples: []rt.ObsSample{
				{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 10, End: 40}, CaptureID: "cam", ParentPTS: 10, HasParentPTS: true, PackedWords: packWordsT(t, []million8cat.Word{{0, 0, 0, 0, 0, 50505, 60606}})},
				{Epoch: 7, Seq: 2, Interval: media.Interval{Start: 50, End: 80}, CaptureID: "cam", ParentPTS: 50, HasParentPTS: true, PackedWords: packWordsT(t, []million8cat.Word{{0, 0, 0, 0, 0, 70707, 80808}})},
			},
		},
		{
			track: "stl", through: 100,
			samples: []rt.ObsSample{{Epoch: 7, Seq: 1, Interval: media.Interval{Start: 5, End: 6}, PackedWords: packWordsT(t, stl0)}},
		},
	}

	var baseline []rt.Value
	runSequential := func(order []int) ([]rt.Value, rt.Reply) {
		var got []rt.Value
		_, step := newM8Actor(7, func(v []rt.Value) string {
			got = slices.Clone(v)
			return "yes"
		})
		s, err := rt.Bind8(c, b, step)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cancel()
		// Interleave observations round-robin in the given track order.
		maxSteps := 3
		for stepIdx := range maxSteps {
			for _, idx := range order {
				sc := scripts[idx]
				if stepIdx < len(sc.samples) {
					if _, err := s.Observe8(sc.track, sc.samples[stepIdx]); err != nil {
						t.Fatalf("track %s step %d: %v", sc.track, stepIdx, err)
					}
				}
			}
		}
		var r rt.Reply
		for _, idx := range order {
			sc := scripts[idx]
			r, err = s.Advance(sc.track, 7, sc.through)
			if err != nil {
				t.Fatalf("advance %s: %v", sc.track, err)
			}
		}
		return got, r
	}

	orders := [][]int{
		{0, 1, 2, 3, 4, 5, 6, 7},
		{7, 6, 5, 4, 3, 2, 1, 0},
		{4, 3, 6, 5, 2, 7, 1, 0}, // children before parents
		{2, 5, 3, 0, 6, 4, 1, 7},
	}
	for i, ord := range orders {
		vals, r := runSequential(ord)
		if r.Status != "final" || r.Verdict != "yes" || r.Gaps != 0 || r.Dropped != 0 {
			t.Fatalf("order %d: reply = %+v", i, r)
		}
		if i == 0 {
			baseline = vals
		} else if !reflect.DeepEqual(vals, baseline) {
			t.Fatalf("order %d diverged:\n got: %+v\nwant: %+v", i, vals, baseline)
		}
	}

	// Now run 12 concurrent 8-goroutine interleaved executions under -race and verify exact invariance!
	for trial := range 12 {
		var got []rt.Value
		_, step := newM8Actor(7, func(v []rt.Value) string {
			got = slices.Clone(v)
			return "yes"
		})
		s, err := rt.Bind8(c, b, step)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, sc := range scripts {
			sc := sc
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for _, sm := range sc.samples {
					if _, err := s.Observe8(sc.track, sm); err != nil {
						t.Errorf("trial %d observe %s: %v", trial, sc.track, err)
						return
					}
				}
				if _, err := s.Advance(sc.track, 7, sc.through); err != nil {
					t.Errorf("trial %d advance %s: %v", trial, sc.track, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		<-s.Done()
		term, ok := s.Terminal()
		if !ok || term.Status != "final" || term.Verdict != "yes" || term.Gaps != 0 {
			t.Fatalf("trial %d terminal = (%+v, %v)", trial, term, ok)
		}
		if !reflect.DeepEqual(got, baseline) {
			t.Fatalf("trial %d concurrent values diverged:\n got: %+v\nwant: %+v", trial, got, baseline)
		}
	}
}

func TestInterruptionRecoveryDeadlineAndRaceCancellation(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}
	tr := makeObsTrack(t, "aud", "src_aud", "pts", million8cat.SchemaAudioCausal1, 1, 0)
	c := rt.Contract{
		Name: "lifecycle", Clock: "pts", Audience: "reader",
		Events: 4, Bytes: 4096, DeadlineMS: 500,
		Observations: &rt.ObservationPlan{
			Catalog:  million8cat.CatalogID,
			Tracks:   []rt.ObsTrack{tr},
			Measures: []rt.ObsMeasure{{Name: "b0", Op: "band_bin", Track: "aud", Index: 0, Band: 0, ResultKind: "band_bin"}},
		},
	}
	b := rt.ObsBinding{
		Scope: "s", Audience: "reader", Epoch: 1, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
		Sources: map[string]rt.ObsTrackGrant{tr.Source: makeGrant(t, tr, pts, nil, false)},
	}

	// 1. Divergent actor transition fails closed: session cancels, Done closes, Terminal is cancelled, subsequent calls get ErrClosed.
	t.Run("DivergentActorFailsClosed", func(t *testing.T) {
		s, err := rt.Bind8(c, b, func(e rt.Event) (rt.Outcome, error) {
			return rt.Outcome{Status: "preview", Verdict: "yes", Effect: "none", Receipt: e.Receipt + 99}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Observe8("aud", rt.ObsSample{Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: make([]byte, 20)}); err == nil || !strings.Contains(err.Error(), "F5-ACTOR") {
			t.Fatalf("expected F5-ACTOR error, got %v", err)
		}
		select {
		case <-s.Done():
		default:
			t.Fatal("Done not closed after divergent actor")
		}
		term, ok := s.Terminal()
		if !ok || term.Status != "cancelled" {
			t.Fatalf("Terminal = (%+v, %v), want cancelled", term, ok)
		}
		if _, err := s.Advance("aud", 1, 100); !errors.Is(err, media.ErrClosed) {
			t.Fatalf("post-failure Advance = %v, want ErrClosed", err)
		}
	})

	// 2. Actor returning explicit error fails closed cleanly.
	t.Run("ActorErrorFailsClosed", func(t *testing.T) {
		boom := fmt.Errorf("actor boom")
		s, err := rt.Bind8(c, b, func(rt.Event) (rt.Outcome, error) { return rt.Outcome{}, boom })
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Cancel(); !errors.Is(err, boom) {
			t.Fatalf("expected boom, got %v", err)
		}
		term, ok := s.Terminal()
		if !ok || term.Status != "cancelled" {
			t.Fatalf("Terminal = (%+v, %v), want cancelled", term, ok)
		}
	})

	// 3. Deadline expiry cancels idle session cleanly.
	t.Run("DeadlineCancelsIdleSession", func(t *testing.T) {
		cShort := c.Clone()
		cShort.DeadlineMS = 5
		_, step := newM8Actor(1, func([]rt.Value) string { return "yes" })
		s, err := rt.Bind8(cShort, b, step)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-s.Done():
			term, ok := s.Terminal()
			if !ok || term.Status != "cancelled" {
				t.Fatalf("deadline terminal = (%+v, %v)", term, ok)
			}
		case <-time.After(time.Second):
			t.Fatal("session deadline did not fire")
		}
		if _, err := s.Advance("aud", 1, 100); !errors.Is(err, media.ErrClosed) {
			t.Fatalf("post-deadline Advance = %v, want ErrClosed", err)
		}
	})

	// 4. Racing Cancel vs Advance across copied ObsSession produces strictly one terminal reply.
	t.Run("SingleTerminalUnderConcurrentRace", func(t *testing.T) {
		_, step := newM8Actor(1, func([]rt.Value) string { return "yes" })
		s, err := rt.Bind8(c, b, step)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Observe8("aud", rt.ObsSample{Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: make([]byte, 20)}); err != nil {
			t.Fatal(err)
		}
		copied := *s
		var wg sync.WaitGroup
		results := make(chan rt.Reply, 16)
		start := make(chan struct{})
		for i := range 16 {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				var r rt.Reply
				var err error
				if i%2 == 0 {
					r, err = s.Cancel()
				} else {
					r, err = copied.Advance("aud", 1, 100)
				}
				if err == nil {
					results <- r
				} else if !errors.Is(err, media.ErrClosed) {
					t.Errorf("unexpected race error: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		var got []rt.Reply
		for r := range results {
			got = append(got, r)
		}
		if len(got) != 1 {
			t.Fatalf("expected exactly 1 terminal reply, got %d: %+v", len(got), got)
		}
		term, ok := s.Terminal()
		if !ok || term != got[0] {
			t.Fatalf("Terminal() = (%+v, %v), want %+v", term, ok, got[0])
		}
	})
}

func TestUniqueOverlapAndUncertainClockWatermark(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}
	pcm := media.Clock{ID: "pcm", Num: 1, Den: 16000}

	tAud := makeObsTrack(t, "aud", "src_aud", "pcm", million8cat.SchemaAudioCausal1, 1, 0)
	tDlg := makeObsTrack(t, "dlg", "src_dlg", "pts", million8cat.SchemaDialogueBytes1, 1, 64)

	c := rt.Contract{
		Name: "unique_clock_test", Clock: "pts", Audience: "reader",
		Events: 8, Bytes: 4096, DeadlineMS: 2000,
		Mappings: []rt.Mapping{{Clock: "pcm", MaxErrorMS: 5}},
		Observations: &rt.ObservationPlan{
			Catalog: million8cat.CatalogID,
			Tracks:  []rt.ObsTrack{tAud, tDlg},
			Joins:   []rt.ObsJoin{{Left: "aud", Right: "dlg", Kind: "unique"}},
			Measures: []rt.ObsMeasure{
				{Name: "b0", Op: "band_bin", Track: "aud", Index: 0, Band: 0, ResultKind: "band_bin"},
				{Name: "d0", Op: "text", Track: "dlg", Index: 0, ResultKind: "text"},
			},
		},
	}
	b := rt.ObsBinding{
		Scope: "s", Audience: "reader", Epoch: 1, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
		Sources: map[string]rt.ObsTrackGrant{
			tAud.Source: makeGrant(t, tAud, pcm, &media.Mapping{Offset: 5, Error: 2}, false),
			tDlg.Source: makeGrant(t, tDlg, pts, nil, false),
		},
	}

	_, step := newM8Actor(1, func([]rt.Value) string { return "yes" })
	s, err := rt.Bind8(c, b, step)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cancel()

	// Audio [0, 320) at 16kHz with Offset=5, Error=2 maps to [3, 27) (strictly inside [0, 100)).
	// Dialogue [0, 30) overlaps [3, 27) certainly (even under +-2ms margin).
	if _, err := s.Observe8("aud", rt.ObsSample{Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 320}, PackedWords: make([]byte, 20)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Observe8("dlg", rt.ObsSample{Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 30}, PackedWords: packByteWindowT(t, []byte("ok"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Advance("dlg", 1, 100); err != nil {
		t.Fatal(err)
	}
	// Watermark 1520 -> (1520/16)+5-2 = 98 < 100 (uncertainty delays finality!).
	r, err := s.Advance("aud", 1, 1520)
	if err != nil || r.Status != "waiting" {
		t.Fatalf("watermark 1520 ignored clock error: %+v, %v", r, err)
	}
	if _, err := s.Advance("aud", 1, 1519); !errors.Is(err, media.ErrLate) {
		t.Fatalf("backwards watermark: %v", err)
	}
	// Watermark 1552 -> (1552/16)+5-2 = 100 >= 100 -> settles final!
	r, err = s.Advance("aud", 1, 1552)
	if err != nil || r.Status != "final" || r.Verdict != "yes" {
		t.Fatalf("final at 1552 = %+v, %v", r, err)
	}

	// Boundary uncertainty: Offset=0, Error=1 makes [0, 320) map to [-1, 21) -> straddles window start -> abstain!
	b.Sources[tAud.Source] = makeGrant(t, tAud, pcm, &media.Mapping{Offset: 0, Error: 1}, false)
	_, step2 := newM8Actor(1, func([]rt.Value) string { return "yes" })
	s2, err := rt.Bind8(c, b, step2)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Cancel()
	if _, err := s2.Observe8("aud", rt.ObsSample{Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 320}, PackedWords: make([]byte, 20)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Observe8("dlg", rt.ObsSample{Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 30}, PackedWords: packByteWindowT(t, []byte("ok"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Advance("dlg", 1, 100); err != nil {
		t.Fatal(err)
	}
	r2, err := s2.Advance("aud", 1, 1616)
	if err != nil || r2.Status != "abstain" {
		t.Fatalf("boundary-uncertain window = %+v, %v; want abstain", r2, err)
	}
}

func TestUnusedLaneReservedIDsEventQuotaAndImmutability(t *testing.T) {
	pts := media.Clock{ID: "pts", Num: 1, Den: 1000}

	// 1. Reserved glyph ID >= 1,000,000 in unused lanes of 1-word and text schemas must be rejected.
	t.Run("UnusedLaneReservedGlyphs", func(t *testing.T) {
		schemas := []struct {
			schema string
			op     string
			field  string
			band   uint64
			kind   string
		}{
			{million8cat.SchemaAudioCausal1, "band_bin", "", 0, "band_bin"},
			{million8cat.SchemaNoiseCausal1, "feature", "rms", 0, "level_code"},
			{million8cat.SchemaMotion1, "feature", "mean_luma", 0, "level_code"},
			{million8cat.SchemaDialogueBytes1, "text", "", 0, "text"},
		}
		for _, sc := range schemas {
			t.Run(sc.schema, func(t *testing.T) {
				tr := makeObsTrack(t, "tr", "src", "pts", sc.schema, 1, 64)
				c := rt.Contract{
					Name: "lane_check", Clock: "pts", Audience: "reader",
					Events: 4, Bytes: 4096, DeadlineMS: 2000,
					Observations: &rt.ObservationPlan{
						Catalog: million8cat.CatalogID,
						Tracks:  []rt.ObsTrack{tr},
						Measures: []rt.ObsMeasure{{
							Name: "m", Op: sc.op, Track: "tr", Field: sc.field, Band: sc.band, Index: 0, ResultKind: sc.kind,
						}},
					},
				}
				b := rt.ObsBinding{
					Scope: "s", Audience: "reader", Epoch: 1, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
					Sources: map[string]rt.ObsTrackGrant{tr.Source: makeGrant(t, tr, pts, nil, false)},
				}
				_, step := newM8Actor(1, func([]rt.Value) string { return "yes" })
				s, err := rt.Bind8(c, b, step)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Cancel()

				// Lane 7 is unused by band 0, rms (lane 0), mean_luma (lane 0), and 0-byte text.
				bad := packRawWord20([8]uint32{0, 0, 0, 0, 0, 0, 0, million8cat.Count})
				if _, err := s.Observe8("tr", rt.ObsSample{
					Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: bad,
				}); !errors.Is(err, media.ErrInvalid) {
					t.Fatalf("%s accepted reserved glyph in unused lane 7: %v", sc.schema, err)
				}
				// Valid all-zero word recovers cleanly at seq=1.
				if _, err := s.Observe8("tr", rt.ObsSample{
					Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 10}, PackedWords: make([]byte, 20),
				}); err != nil {
					t.Fatalf("%s recovery failed: %v", sc.schema, err)
				}
			})
		}
	})

	// 2. Event quota overflow & tighter ObsBinding.MaxBytes & post-Bind8 mutation isolation.
	t.Run("EventQuotaTighterMaxBytesAndIsolation", func(t *testing.T) {
		pcm := media.Clock{ID: "pcm", Num: 1, Den: 16000}
		tr := makeObsTrack(t, "aud", "src_aud", "pcm", million8cat.SchemaAudioCausal1, 1, 0)
		c := rt.Contract{
			Name: "quota_iso", Clock: "pts", Audience: "reader",
			Events: 1, Bytes: 4096, DeadlineMS: 2000, Recording: true,
			Mappings: []rt.Mapping{{Clock: "pcm", MaxErrorMS: 5}},
			Observations: &rt.ObservationPlan{
				Catalog:  million8cat.CatalogID,
				Tracks:   []rt.ObsTrack{tr},
				Measures: []rt.ObsMeasure{{Name: "b0", Op: "band_bin", Track: "aud", Band: 0, Index: 0, ResultKind: "band_bin"}},
			},
		}
		mp := &media.Mapping{Offset: 0, Error: 0}
		b := rt.ObsBinding{
			Scope: "s", Audience: "reader", Epoch: 1, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
			MaxBytes: 20, // tighter than Contract.Bytes (4096): allows exactly one 20-byte word
			Sources:  map[string]rt.ObsTrackGrant{tr.Source: makeGrant(t, tr, pcm, mp, true)},
		}
		_, step := newM8Actor(1, func([]rt.Value) string { return "yes" })
		s, err := rt.Bind8(c, b, step)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cancel()

		// Mutate caller's Mapping, Sources, and Contract after Bind8 -> must not affect session!
		mp.Error = 999
		mp.Offset = 999
		delete(b.Sources, tr.Source)
		c.Observations.Tracks[0].ID = "corrupted"

		if _, err := s.Observe8("aud", rt.ObsSample{Epoch: 1, Seq: 1, Interval: media.Interval{Start: 0, End: 320}, PackedWords: make([]byte, 20)}); err != nil {
			t.Fatalf("first sample failed after caller mutation: %v", err)
		}
		// Second sample hits both Events=1 and tighter MaxBytes=20 -> ErrBackpressure.
		if _, err := s.Observe8("aud", rt.ObsSample{Epoch: 1, Seq: 2, Interval: media.Interval{Start: 320, End: 640}, PackedWords: make([]byte, 20)}); !errors.Is(err, media.ErrBackpressure) {
			t.Fatalf("expected ErrBackpressure on event/byte quota overflow, got %v", err)
		}
	})

	// 3. Caption Gap revokes retained cue on that span and prevents revival.
	t.Run("CaptionGapRevokesCue", func(t *testing.T) {
		tCap := makeObsTrack(t, "cap", "src_cap", "pts", million8cat.SchemaCaptionsBytes1, 1, 256)
		c := rt.Contract{
			Name: "cap_gap", Clock: "pts", Audience: "reader",
			Events: 4, Bytes: 4096, DeadlineMS: 2000, Recording: true,
			Observations: &rt.ObservationPlan{
				Catalog:  million8cat.CatalogID,
				Tracks:   []rt.ObsTrack{tCap},
				Measures: []rt.ObsMeasure{{Name: "c0", Op: "text", Track: "cap", Index: 0, ResultKind: "text"}},
			},
		}
		b := rt.ObsBinding{
			Scope: "s", Audience: "reader", Epoch: 1, Clock: pts, Interval: media.Interval{Start: 0, End: 100},
			Sources: map[string]rt.ObsTrackGrant{tCap.Source: makeGrant(t, tCap, pts, nil, true)},
		}
		_, step := newM8Actor(1, func([]rt.Value) string { return "yes" })
		s, err := rt.Bind8(c, b, step)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cancel()
		span := media.Interval{Start: 10, End: 30}
		if _, err := s.Observe8("cap", rt.ObsSample{
			Epoch: 1, Seq: 1, Interval: span, CueID: "c1", Revision: 1, Final: false,
			PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "c1", StartPTSNS: 10_000_000, EndPTSNS: 30_000_000, Revision: 1, Final: false, Text: "draft"}),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Gap("cap", 1, 2, span); err != nil {
			t.Fatal(err)
		}
		// Revived cue "c1" after explicit Gap on its span must be rejected as superseded.
		if _, err := s.Observe8("cap", rt.ObsSample{
			Epoch: 1, Seq: 3, Interval: span, CueID: "c1", Revision: 2, Final: true,
			PackedWords: packCaptionT(t, million8cat.CaptionRecord{CueID: "c1", StartPTSNS: 10_000_000, EndPTSNS: 30_000_000, Revision: 2, Final: true, Text: "revived"}),
		}); !errors.Is(err, media.ErrSuperseded) {
			t.Fatalf("revived caption after Gap = %v, want ErrSuperseded", err)
		}
		r, err := s.Advance("cap", 1, 100)
		if err != nil || r.Status != "abstain" || r.Gaps != 1 {
			t.Fatalf("final after caption Gap = %+v, %v", r, err)
		}
	})
}
