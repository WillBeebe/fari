// Package spelling implements Fari 4 Package F: legacy canonical codecs,
// Preserved<T,D>, Nectere packed grammar codec, Packed1 derivable canonical
// codec & nibble carrier, wire-fit checks, exact acoustic PCM size formulas &
// typed audio evidence wrappers, and domain-separated SHA-256 identities.
package spelling

import (
	"sync"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Compile-time check that *Registry implements spec.CodecRegistry.
var _ spec.CodecRegistry = (*Registry)(nil)

// DefaultMaxZeroSizeElements caps decoded element counts for sequences whose
// element minimum encoded size is 0 bytes (e.g. Seq<Unit, 0, MaxUint32>) so a
// tiny varint cannot trigger unbounded allocation when Registry.MaxZeroSizeElements
// is unset.
const DefaultMaxZeroSizeElements uint64 = 1 << 20

// OpaqueCodecHandler supplies runtime byte-level encoding and decoding for an
// approved defining-module opaque Packed1 codec.
//
// Encode must return the canonical byte encoding of val (its length is checked
// against the descriptor's byte bounds). Decode must decode one value from the
// prefix of src and return (val, remaining, err); consumed byte length is
// checked against the descriptor's byte bounds.
type OpaqueCodecHandler struct {
	Encode func(val any) ([]byte, error)
	Decode func(src []byte) (val any, rest []byte, err error)
}

// Registry implements spec.CodecRegistry and holds optional nominal record,
// choice, and approved opaque codec definitions for Packed1 derivation.
type Registry struct {
	Records             map[spec.NominalID]spec.RecordDefIR
	Choices             map[spec.NominalID]spec.ChoiceDefIR
	OpaqueCodecs        map[spec.NominalID]spec.CodecDescriptor
	OpaqueHandlers      map[spec.NominalID]OpaqueCodecHandler
	MaxZeroSizeElements uint64

	mu             sync.RWMutex
	gen            uint64
	cachedRecCount int
	cachedChCount  int
	cachedOpCount  int
	packedPlans    map[string]*Packed1Plan
}

// NewRegistry creates an empty codec registry.
func NewRegistry() *Registry {
	return &Registry{
		Records:        make(map[spec.NominalID]spec.RecordDefIR),
		Choices:        make(map[spec.NominalID]spec.ChoiceDefIR),
		OpaqueCodecs:   make(map[spec.NominalID]spec.CodecDescriptor),
		OpaqueHandlers: make(map[spec.NominalID]OpaqueCodecHandler),
		packedPlans:    make(map[string]*Packed1Plan),
	}
}

func (r *Registry) invalidatePackedCacheLocked() {
	r.gen++
	if len(r.packedPlans) > 0 {
		clear(r.packedPlans)
	}
}

// InvalidatePackedCache clears cached compiled Packed1Plan entries.
func (r *Registry) InvalidatePackedCache() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.invalidatePackedCacheLocked()
}

// RegisterRecord registers a nominal record definition for Packed1 derivation.
func (r *Registry) RegisterRecord(def spec.RecordDefIR) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Records == nil {
		r.Records = make(map[spec.NominalID]spec.RecordDefIR)
	}
	r.Records[def.ID] = def
	r.invalidatePackedCacheLocked()
}

// RegisterChoice registers a nominal closed choice definition for Packed1 derivation.
func (r *Registry) RegisterChoice(def spec.ChoiceDefIR) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Choices == nil {
		r.Choices = make(map[spec.NominalID]spec.ChoiceDefIR)
	}
	r.Choices[def.ID] = def
	r.invalidatePackedCacheLocked()
}

// RegisterOpaqueCodec registers an approved defining-module codec descriptor
// for an opaque nominal type.
func (r *Registry) RegisterOpaqueCodec(id spec.NominalID, desc spec.CodecDescriptor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.OpaqueCodecs == nil {
		r.OpaqueCodecs = make(map[spec.NominalID]spec.CodecDescriptor)
	}
	r.OpaqueCodecs[id] = desc
	r.invalidatePackedCacheLocked()
}

// RegisterOpaqueCodecWithHandler registers an approved defining-module codec
// descriptor together with its runtime encode/decode callbacks.
func (r *Registry) RegisterOpaqueCodecWithHandler(id spec.NominalID, desc spec.CodecDescriptor, handler OpaqueCodecHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.OpaqueCodecs == nil {
		r.OpaqueCodecs = make(map[spec.NominalID]spec.CodecDescriptor)
	}
	r.OpaqueCodecs[id] = desc
	if r.OpaqueHandlers == nil {
		r.OpaqueHandlers = make(map[spec.NominalID]OpaqueCodecHandler)
	}
	r.OpaqueHandlers[id] = handler
	r.invalidatePackedCacheLocked()
}

// RegisterModule registers all records and choices declared in mod.
func (r *Registry) RegisterModule(mod *spec.ModuleIR) {
	if mod == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Records == nil {
		r.Records = make(map[spec.NominalID]spec.RecordDefIR)
	}
	for _, rec := range mod.Records {
		r.Records[rec.ID] = rec
	}
	if r.Choices == nil {
		r.Choices = make(map[spec.NominalID]spec.ChoiceDefIR)
	}
	for _, ch := range mod.Choices {
		r.Choices[ch.ID] = ch
	}
	r.invalidatePackedCacheLocked()
}

func (r *Registry) maxZeroSizeElements() uint64 {
	if r != nil && r.MaxZeroSizeElements > 0 {
		return r.MaxZeroSizeElements
	}
	return DefaultMaxZeroSizeElements
}
