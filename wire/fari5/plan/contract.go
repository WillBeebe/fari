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
	return c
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
