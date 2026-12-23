// Package plan is the data shared by the offline compiler and the host.
// It contains no permissions, host implementations or compiler internals.
package plan

import (
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/media/modality"
)

// Contract describes what a program may request. It never contains a permit.
type Contract struct {
	Name, Clock, Audience     string
	Events, Bytes, DeadlineMS uint64
	Recording                 bool
	Tracks                    []Track
	Mappings                  []Mapping
	Joins                     []Join
	Measures                  []Measure
	Observations              *ObservationPlan `json:"observations,omitempty"`
}

// ObservationPlan describes a Million8 observation conversation (fari.conversation/2).
type ObservationPlan struct {
	Catalog  string       `json:"catalog"`
	Tracks   []ObsTrack   `json:"tracks"`
	Joins    []ObsJoin    `json:"joins"`
	Measures []ObsMeasure `json:"measures"`
}

// ObsTrack declares one Million8 observation track bound to a pinned schema.
type ObsTrack struct {
	ID              string `json:"id"`
	Source          string `json:"source"`
	Clock           string `json:"clock"`
	Schema          string `json:"schema"`
	SchemaDigest    string `json:"schema_digest"`
	Domain          int    `json:"domain"`
	Count           uint64 `json:"count"`
	MinWords        int    `json:"min_words"`
	MaxWords        int    `json:"max_words"`
	MaxBytes        uint64 `json:"max_bytes"`
	Timing          string `json:"timing"`
	LookaheadFrames int    `json:"lookahead_frames"`
}

// ObsJoin relates two Million8 observation tracks via a "parent" or "unique" join.
type ObsJoin struct {
	Left  string `json:"left"`
	Right string `json:"right"`
	Kind  string `json:"kind"` // "parent" or "unique"
}

// ObsMeasure projects one typed value from a Million8 observation track.
type ObsMeasure struct {
	Name       string `json:"name"`
	Op         string `json:"op"`
	Track      string `json:"track"`
	Field      string `json:"field"`
	Index      uint64 `json:"index"`
	WordIndex  int    `json:"word_index"`
	Lane       int    `json:"lane"`
	FlatID     int    `json:"flat_id"`
	Component  int    `json:"component"`
	Band       uint64 `json:"band"`
	TileX      uint64 `json:"tile_x"`
	TileY      uint64 `json:"tile_y"`
	ResultKind string `json:"result_kind"`
	Unit       string `json:"unit"`
	Lower      uint64 `json:"lower"`
	Upper      uint64 `json:"upper"`
	MaxBytes   uint64 `json:"max_bytes"`
}

// Clone returns a deep copy of the observation plan, preserving nil.
func (o *ObservationPlan) Clone() *ObservationPlan {
	if o == nil {
		return nil
	}
	cp := *o
	cp.Tracks = slices.Clone(o.Tracks)
	cp.Joins = slices.Clone(o.Joins)
	cp.Measures = slices.Clone(o.Measures)
	return &cp
}

type Track struct {
	ID, Source, Clock        string
	Kind                     modality.Kind
	Count                    uint64
	Rate, Channels, Frames   uint64
	Width, Height, TextBytes uint64
}

type Mapping struct {
	Clock      string
	MaxErrorMS uint64
}

// Join orders Left by its unique guaranteed overlaps with Right in PTS order.
type Join struct{ Left, Right string }

type Measure struct {
	Name, Op, Track, Reference string
	Index                      uint64
	Model                      string
	Budget                     uint64
}

// Clone isolates host-side inspection from the checked contract.
func (c Contract) Clone() Contract {
	c.Tracks = slices.Clone(c.Tracks)
	c.Mappings = slices.Clone(c.Mappings)
	c.Joins = slices.Clone(c.Joins)
	c.Measures = slices.Clone(c.Measures)
	c.Observations = c.Observations.Clone()
	return c
}

// IsMillion8 reports whether this contract uses the Million8 observation plan.
func (c Contract) IsMillion8() bool {
	return c.Observations != nil
}

// ABI returns the conversation contract ABI identifier.
func (c Contract) ABI() string {
	if c.IsMillion8() {
		return "fari.conversation/2"
	}
	return "fari.conversation/1"
}

// MeasureCount returns the number of projected measurements for v1 or Million8 contracts.
func (c Contract) MeasureCount() int {
	if c.IsMillion8() {
		return len(c.Observations.Measures)
	}
	return len(c.Measures)
}

// MeasureIsText reports whether measurement i projects a UTF-8 text value.
func (c Contract) MeasureIsText(i int) bool {
	if i < 0 {
		return false
	}
	if c.IsMillion8() {
		if i >= len(c.Observations.Measures) {
			return false
		}
		return c.Observations.Measures[i].ResultKind == "text"
	}
	if i >= len(c.Measures) {
		return false
	}
	return c.Measures[i].Op == "text"
}

// MeasureMaxBytes returns the maximum UTF-8 byte length for text measurement i,
// or 0 if i is out of bounds or not a text measurement.
func (c Contract) MeasureMaxBytes(i int) uint64 {
	if !c.MeasureIsText(i) {
		return 0
	}
	if c.IsMillion8() {
		return c.Observations.Measures[i].MaxBytes
	}
	trackID := c.Measures[i].Track
	for _, t := range c.Tracks {
		if t.ID == trackID {
			return t.TextBytes
		}
	}
	return 0
}

// Event is the admitted input of the generated pure actor. The decision
// receives only Values, never the transport identifiers or trial order.
type Event struct {
	Epoch, Revision uint64
	// Receipt orders admissions within the epoch, including watermarks
	// that leave Revision unchanged. Worker numbers are one-based in
	// declaration order. A completion echoes its dispatch receipt.
	Receipt, Worker, Request            uint64
	Failed                              bool
	Changed, Finished, Cancelled, Valid bool
	Values                              []Value
}

type Value struct {
	Number uint64
	Text   string
}

// Ticket records the receipt pair for one declared effect. Cancellation
// retires a live request without fabricating a response.
type Ticket struct {
	Request, Response uint64
	Failed, Retired   bool
}

type Outcome struct {
	Status, Verdict, Effect string
	Receipt                 uint64
	Jobs                    []Ticket
}

type Transition func(Event) (Outcome, error)

func (c Contract) WorkerCount() int {
	n := 0
	for _, m := range c.Measures {
		if m.Op == "level" {
			n++
		}
	}
	return n
}
