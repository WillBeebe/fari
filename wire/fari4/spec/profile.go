package spec

import (
	"maps"

	"github.com/WillBeebe/fari/wire/fari4/spec/internal/costpolicy"
	"github.com/WillBeebe/fari/wire/limits"
)

// Initial conformance profile ceilings from Chapter 09.
const (
	DefaultMaxTypeNesting         = 64
	DefaultMaxStaticBinders       = 32
	DefaultMaxOpenRowTails        = 1
	DefaultMaxTypeNodes           = 65536
	DefaultMaxClosedInstances     = 4096
	DefaultMaxCoeffBits           = 256
	DefaultMaxConstraintsPerBody  = 4096
	DefaultMaxProofStepsAndSplits = 65536
	DefaultMaxFiniteEnum          = 4096
	DefaultMaxExpandedSteps       = 4096
	DefaultMaxIdentLen            = 64
	DefaultMaxTokensPerFile       = 1 << 20
	DefaultMaxParseNesting        = 128
	DefaultMaxDecls               = 4096
	DefaultMaxMountedCompact      = 80
	DefaultMaxMountedReference    = 4096
)

// PrimitiveCost declares a bounded static work cost for a single primitive.
type PrimitiveCost struct {
	Steps      uint64 `json:"steps"`
	AllocBytes uint64 `json:"alloc_bytes,omitempty"`
	PerElement uint64 `json:"per_element,omitempty"`
}

// Profile binds all compiler capacity ceilings, wire limits, and runtime work tables.
// Profile changes invalidate prior admission results (Chapter 09).
type Profile struct {
	Name                   string                   `json:"name"`
	Target                 TargetKind               `json:"target"`
	MaxTypeNesting         int                      `json:"max_type_nesting"`
	MaxStaticBinders       int                      `json:"max_static_binders"`
	MaxOpenRowTails        int                      `json:"max_open_row_tails"`
	MaxTypeNodes           int                      `json:"max_type_nodes"`
	MaxClosedInstances     int                      `json:"max_closed_instances"`
	MaxCoeffBits           int                      `json:"max_coeff_bits"`
	MaxConstraintsPerBody  int                      `json:"max_constraints_per_body"`
	MaxProofStepsAndSplits int                      `json:"max_proof_steps_and_splits"`
	MaxFiniteEnum          int                      `json:"max_finite_enum"`
	MaxExpandedSteps       uint64                   `json:"max_expanded_steps"`
	MaxTokensPerFile       int                      `json:"max_tokens_per_file"`
	MaxParseNesting        int                      `json:"max_parse_nesting"`
	MaxDecls               int                      `json:"max_decls"`
	MaxMountedOccurrences  uint64                   `json:"max_mounted_occurrences"`
	MaxPeakAllocBytes      uint64                   `json:"max_peak_alloc_bytes,omitempty"`
	MaxTotalAllocBytes     uint64                   `json:"max_total_alloc_bytes,omitempty"`
	AllowAnimation         bool                     `json:"allow_animation"`
	Wire                   limits.Limits            `json:"wire"`
	Primitives             map[string]PrimitiveCost `json:"primitives,omitempty"`
}

// TargetKind identifies the selected compilation/execution target.
type TargetKind string

const (
	TargetCheck     TargetKind = "check"
	TargetGoLibrary TargetKind = "go_library"
	TargetGoCustody TargetKind = "go_custody"
	TargetGoExec    TargetKind = "go_exec"
	TargetGoHTML    TargetKind = "go_html"
	TargetCSS       TargetKind = "css"
	TargetSwift     TargetKind = "swift"
	TargetJS        TargetKind = "js"
	TargetPython    TargetKind = "python"
	TargetWeb       TargetKind = "web"
	TargetGame      TargetKind = "game"
	TargetCanvas    TargetKind = "canvas"
	TargetAnimation TargetKind = "animation"
	TargetPlay      TargetKind = "play"
	TargetRust      TargetKind = "rust"
)

// Evaluate the built-in Fari schedules once. Each profile gets its
// own copy so hosts can customize costs without changing future admissions.
var (
	defaultPrimitiveCosts = mustPrimitiveWorkTable(false)
	custodyPrimitiveCosts = mustPrimitiveWorkTable(true)
)

func mustPrimitiveWorkTable(custody bool) map[string]PrimitiveCost {
	groups, err := costpolicy.Schedule(custody)
	if err != nil {
		panic("invalid built-in Fari work schedule: " + err.Error())
	}
	table := make(map[string]PrimitiveCost)
	if custody {
		for name, op := range custodyOpTable {
			table[name] = op.Cost
		}
	}
	for _, group := range groups {
		cost := PrimitiveCost{Steps: group.Steps(), PerElement: group.PerElement()}
		for _, name := range group.Names() {
			if _, exists := table[name]; exists {
				panic("duplicate built-in Fari work cost for " + name)
			}
			table[name] = cost
		}
	}
	return table
}

// DefaultPrimitiveWorkTable returns the finite work table for built-in primitives.
func DefaultPrimitiveWorkTable() map[string]PrimitiveCost {
	return maps.Clone(defaultPrimitiveCosts)
}

// DefaultProfile returns the normative v1 reference conformance profile.
func DefaultProfile() Profile {
	return Profile{
		Name:                   "reference-v1",
		Target:                 TargetCheck,
		MaxTypeNesting:         DefaultMaxTypeNesting,
		MaxStaticBinders:       DefaultMaxStaticBinders,
		MaxOpenRowTails:        DefaultMaxOpenRowTails,
		MaxTypeNodes:           DefaultMaxTypeNodes,
		MaxClosedInstances:     DefaultMaxClosedInstances,
		MaxCoeffBits:           DefaultMaxCoeffBits,
		MaxConstraintsPerBody:  DefaultMaxConstraintsPerBody,
		MaxProofStepsAndSplits: DefaultMaxProofStepsAndSplits,
		MaxFiniteEnum:          DefaultMaxFiniteEnum,
		MaxExpandedSteps:       DefaultMaxExpandedSteps,
		MaxTokensPerFile:       DefaultMaxTokensPerFile,
		MaxParseNesting:        DefaultMaxParseNesting,
		MaxDecls:               DefaultMaxDecls,
		MaxMountedOccurrences:  DefaultMaxMountedReference,
		AllowAnimation:         true,
		Wire:                   limits.V1,
		Primitives:             DefaultPrimitiveWorkTable(),
	}
}

// CompactProfile returns the compact host profile (80 mounted occurrences, no animation).
func CompactProfile() Profile {
	p := DefaultProfile()
	p.Name = "compact-v1"
	p.MaxMountedOccurrences = DefaultMaxMountedCompact
	p.AllowAnimation = false
	return p
}

// V0Profile returns a profile bound to legacy fari/stream/v0 frame/stream ceilings.
func V0Profile() Profile {
	p := DefaultProfile()
	p.Name = "reference-v0"
	p.Wire = limits.V0
	return p
}

// PrimitiveCostOf looks up name in the profile's work table.
func (p Profile) PrimitiveCostOf(name string) (PrimitiveCost, bool) {
	if p.Primitives == nil {
		return PrimitiveCost{}, false
	}
	c, ok := p.Primitives[name]
	return c, ok
}
