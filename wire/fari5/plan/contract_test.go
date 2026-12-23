package plan_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/media/modality"
	"github.com/WillBeebe/fari/wire/fari5/plan"
)

func sampleV1Contract() plan.Contract {
	return plan.Contract{
		Name:       "caption_gate",
		Clock:      "pts",
		Audience:   "reader",
		Events:     4,
		Bytes:      4096,
		DeadlineMS: 2000,
		Recording:  false,
		Tracks: []plan.Track{
			{ID: "speech", Source: "comlink", Clock: "pcm", Kind: modality.Audio, Count: 1, Rate: 16000, Channels: 1, Frames: 320},
			{ID: "caption", Source: "prompt", Clock: "pts", Kind: modality.Text, Count: 1, TextBytes: 64},
			{ID: "clip", Source: "cam", Clock: "pts", Kind: modality.Video, Count: 1, Width: 64, Height: 36},
		},
		Mappings: []plan.Mapping{
			{Clock: "pcm", MaxErrorMS: 5},
		},
		Joins: []plan.Join{
			{Left: "speech", Right: "caption"},
		},
		Measures: []plan.Measure{
			{Name: "loud", Op: "amplitude", Track: "speech", Index: 0},
			{Name: "cue", Op: "text", Track: "caption", Index: 0},
			{Name: "score", Op: "level", Track: "clip", Index: 0, Model: "det-v1", Budget: 100},
		},
	}
}

func sampleMillion8Contract() plan.Contract {
	return plan.Contract{
		Name:       "m8_gate",
		Clock:      "pts",
		Audience:   "reader",
		Events:     8,
		Bytes:      8192,
		DeadlineMS: 1000,
		Recording:  true,
		Mappings: []plan.Mapping{
			{Clock: "audio_clk", MaxErrorMS: 2},
		},
		Observations: &plan.ObservationPlan{
			Catalog: "catena8_v1",
			Tracks: []plan.ObsTrack{
				{
					ID:              "aud",
					Source:          "mic",
					Clock:           "audio_clk",
					Schema:          "AudioCausal1",
					SchemaDigest:    strings.Repeat("a", 64),
					Domain:          3,
					Count:           1,
					MinWords:        1,
					MaxWords:        1,
					MaxBytes:        20,
					Timing:          "causal",
					LookaheadFrames: 0,
				},
				{
					ID:              "cap",
					Source:          "asr",
					Clock:           "pts",
					Schema:          "CaptionsBytes1",
					SchemaDigest:    strings.Repeat("b", 64),
					Domain:          2,
					Count:           1,
					MinWords:        1,
					MaxWords:        144,
					MaxBytes:        256,
					Timing:          "event",
					LookaheadFrames: 0,
				},
			},
			Joins: []plan.ObsJoin{
				{Left: "noise", Right: "aud", Kind: "parent"},
			},
			Measures: []plan.ObsMeasure{
				{
					Name:       "b5",
					Op:         "band",
					Track:      "aud",
					Field:      "",
					Index:      0,
					WordIndex:  0,
					Lane:       1,
					FlatID:     1,
					Component:  2,
					Band:       5,
					TileX:      0,
					TileY:      0,
					ResultKind: "band_bin",
					Unit:       "band_bin",
					Lower:      0,
					Upper:      99,
					MaxBytes:   0,
				},
				{
					Name:       "cue_text",
					Op:         "caption_text",
					Track:      "cap",
					Field:      "text",
					Index:      0,
					WordIndex:  0,
					Lane:       0,
					FlatID:     0,
					Component:  0,
					Band:       0,
					TileX:      0,
					TileY:      0,
					ResultKind: "text",
					Unit:       "utf8",
					Lower:      0,
					Upper:      0,
					MaxBytes:   256,
				},
			},
		},
	}
}

// Legacy v1 contract struct without Observations; JSON encoding must be byte-identical.
type legacyV1Contract struct {
	Name, Clock, Audience     string
	Events, Bytes, DeadlineMS uint64
	Recording                 bool
	Tracks                    []plan.Track
	Mappings                  []plan.Mapping
	Joins                     []plan.Join
	Measures                  []plan.Measure
}

func TestV1JSONByteIdentical(t *testing.T) {
	c := sampleV1Contract()
	if c.Observations != nil {
		t.Fatal("v1 contract must have nil Observations")
	}
	legacy := legacyV1Contract{
		Name:       c.Name,
		Clock:      c.Clock,
		Audience:   c.Audience,
		Events:     c.Events,
		Bytes:      c.Bytes,
		DeadlineMS: c.DeadlineMS,
		Recording:  c.Recording,
		Tracks:     c.Tracks,
		Mappings:   c.Mappings,
		Joins:      c.Joins,
		Measures:   c.Measures,
	}

	got, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("v1 JSON mismatch:\n got: %s\nwant: %s", got, want)
	}
	if bytes.Contains(got, []byte("observations")) {
		t.Fatalf("v1 JSON must omit observations key: %s", got)
	}

	var decoded plan.Contract
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Observations != nil {
		t.Fatalf("unmarshaled v1 contract has non-nil Observations: %+v", decoded.Observations)
	}
	if !reflect.DeepEqual(decoded, c) {
		t.Fatalf("v1 JSON round-trip mismatch:\n got: %+v\nwant: %+v", decoded, c)
	}
}

func TestMillion8JSONFixedSnakeCaseFields(t *testing.T) {
	c := sampleMillion8Contract()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}

	// Verify exact top-level "observations" key and snake_case fixed keys (no omitempty on inner structs).
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obs, ok := obj["observations"].(map[string]any)
	if !ok {
		t.Fatalf("missing observations object in %s", raw)
	}
	for _, k := range []string{"catalog", "tracks", "joins", "measures"} {
		if _, exists := obs[k]; !exists {
			t.Errorf("ObservationPlan missing key %q", k)
		}
	}

	tracks := obs["tracks"].([]any)
	tr0 := tracks[0].(map[string]any)
	for _, k := range []string{"id", "source", "clock", "schema", "schema_digest", "domain", "count", "min_words", "max_words", "max_bytes", "timing", "lookahead_frames"} {
		if _, exists := tr0[k]; !exists {
			t.Errorf("ObsTrack missing fixed key %q", k)
		}
	}

	joins := obs["joins"].([]any)
	jn0 := joins[0].(map[string]any)
	for _, k := range []string{"left", "right", "kind"} {
		if _, exists := jn0[k]; !exists {
			t.Errorf("ObsJoin missing fixed key %q", k)
		}
	}

	measures := obs["measures"].([]any)
	m0 := measures[0].(map[string]any)
	for _, k := range []string{"name", "op", "track", "field", "index", "word_index", "lane", "flat_id", "component", "band", "tile_x", "tile_y", "result_kind", "unit", "lower", "upper", "max_bytes"} {
		if _, exists := m0[k]; !exists {
			t.Errorf("ObsMeasure missing fixed key %q", k)
		}
	}

	var decoded plan.Contract
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, c) {
		t.Fatalf("Million8 JSON round-trip mismatch:\n got: %+v\nwant: %+v", decoded, c)
	}
}

func TestContractHelpers(t *testing.T) {
	v1 := sampleV1Contract()
	if v1.IsMillion8() {
		t.Error("v1.IsMillion8() = true")
	}
	if v1.ABI() != "fari.conversation/1" {
		t.Errorf("v1.ABI() = %q", v1.ABI())
	}
	if v1.MeasureCount() != 3 {
		t.Errorf("v1.MeasureCount() = %d, want 3", v1.MeasureCount())
	}
	if v1.WorkerCount() != 1 {
		t.Errorf("v1.WorkerCount() = %d, want 1", v1.WorkerCount())
	}
	if v1.MeasureIsText(-1) || v1.MeasureIsText(0) || !v1.MeasureIsText(1) || v1.MeasureIsText(2) || v1.MeasureIsText(3) {
		t.Error("v1.MeasureIsText mismatch")
	}
	if v1.MeasureMaxBytes(-1) != 0 || v1.MeasureMaxBytes(0) != 0 || v1.MeasureMaxBytes(1) != 64 || v1.MeasureMaxBytes(2) != 0 || v1.MeasureMaxBytes(3) != 0 {
		t.Errorf("v1.MeasureMaxBytes mismatch: [1]=%d", v1.MeasureMaxBytes(1))
	}

	// Missing track fallback for v1 text measure returns 0.
	orphan := plan.Contract{Measures: []plan.Measure{{Name: "t", Op: "text", Track: "missing"}}}
	if !orphan.MeasureIsText(0) || orphan.MeasureMaxBytes(0) != 0 {
		t.Errorf("orphan v1 text measure = (%v, %d)", orphan.MeasureIsText(0), orphan.MeasureMaxBytes(0))
	}

	m8 := sampleMillion8Contract()
	if !m8.IsMillion8() {
		t.Error("m8.IsMillion8() = false")
	}
	if m8.ABI() != "fari.conversation/2" {
		t.Errorf("m8.ABI() = %q", m8.ABI())
	}
	if m8.MeasureCount() != 2 {
		t.Errorf("m8.MeasureCount() = %d, want 2", m8.MeasureCount())
	}
	if m8.WorkerCount() != 0 {
		t.Errorf("m8.WorkerCount() = %d, want 0", m8.WorkerCount())
	}
	if m8.MeasureIsText(-1) || m8.MeasureIsText(0) || !m8.MeasureIsText(1) || m8.MeasureIsText(2) {
		t.Error("m8.MeasureIsText mismatch")
	}
	if m8.MeasureMaxBytes(-1) != 0 || m8.MeasureMaxBytes(0) != 0 || m8.MeasureMaxBytes(1) != 256 || m8.MeasureMaxBytes(2) != 0 {
		t.Errorf("m8.MeasureMaxBytes mismatch: [1]=%d", m8.MeasureMaxBytes(1))
	}
}

func TestDeepClone(t *testing.T) {
	// v1 Clone keeps Observations == nil and isolates top-level slices.
	v1 := sampleV1Contract()
	v1Clone := v1.Clone()
	if v1Clone.Observations != nil {
		t.Fatal("v1 clone created non-nil Observations")
	}
	v1Clone.Tracks[0].ID = "mutated"
	v1Clone.Mappings[0].Clock = "mutated"
	v1Clone.Joins[0].Left = "mutated"
	v1Clone.Measures[0].Name = "mutated"
	if v1.Tracks[0].ID != "speech" || v1.Mappings[0].Clock != "pcm" || v1.Joins[0].Left != "speech" || v1.Measures[0].Name != "loud" {
		t.Fatal("v1 Clone shared backing slice memory")
	}

	// nil (*ObservationPlan).Clone() stays nil.
	var nilObs *plan.ObservationPlan
	if nilObs.Clone() != nil {
		t.Fatal("nil ObservationPlan.Clone() returned non-nil")
	}

	// Million8 Clone deep-copies Observations struct and all inner slices.
	m8 := sampleMillion8Contract()
	m8Clone := m8.Clone()
	if m8Clone.Observations == nil || m8Clone.Observations == m8.Observations {
		t.Fatal("m8 Clone did not allocate a distinct ObservationPlan")
	}
	m8Clone.Observations.Catalog = "mutated"
	m8Clone.Observations.Tracks[0].ID = "mutated"
	m8Clone.Observations.Joins[0].Kind = "unique"
	m8Clone.Observations.Measures[0].Name = "mutated"
	m8Clone.Observations.Tracks = append(m8Clone.Observations.Tracks, plan.ObsTrack{ID: "extra"})

	if m8.Observations.Catalog != "catena8_v1" {
		t.Fatal("m8 Clone shared Observations.Catalog")
	}
	if len(m8.Observations.Tracks) != 2 || m8.Observations.Tracks[0].ID != "aud" {
		t.Fatal("m8 Clone shared Observations.Tracks")
	}
	if m8.Observations.Joins[0].Kind != "parent" {
		t.Fatal("m8 Clone shared Observations.Joins")
	}
	if m8.Observations.Measures[0].Name != "b5" {
		t.Fatal("m8 Clone shared Observations.Measures")
	}
}
