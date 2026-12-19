package spec

import "github.com/WillBeebe/fari/wire/limits"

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

// DefaultPrimitiveWorkTable returns the finite work table for built-in primitives.
func DefaultPrimitiveWorkTable() map[string]PrimitiveCost {
	return map[string]PrimitiveCost{
		"len":               {Steps: 1},
		"head":              {Steps: 1},
		"first_of":          {Steps: 1},
		"at":                {Steps: 1},
		"get":               {Steps: 1},
		"append":            {Steps: 1, PerElement: 1},
		"map":               {Steps: 1, PerElement: 1},
		"filter":            {Steps: 1, PerElement: 1},
		"partition":         {Steps: 1, PerElement: 1},
		"zip":               {Steps: 1, PerElement: 1},
		"zip_checked":       {Steps: 1, PerElement: 1},
		"zip_shortest":      {Steps: 1, PerElement: 1},
		"freeze":            {Steps: 1},
		"fields":            {Steps: 1},
		"narrow":            {Steps: 1},
		"eq":                {Steps: 1},
		"same_tokens":       {Steps: 1, PerElement: 1},
		"same_receipt":      {Steps: 1},
		"same_source":       {Steps: 1, PerElement: 1},
		"checked_add":       {Steps: 1},
		"checked_sub":       {Steps: 1},
		"checked_mul":       {Steps: 1},
		"checked_div":       {Steps: 1},
		"checked_percent":   {Steps: 1},
		"line":              {Steps: 1, PerElement: 1},
		"parse_line":        {Steps: 1, PerElement: 1},
		"contains":          {Steps: 1, PerElement: 1},
		"contains_question": {Steps: 1, PerElement: 1},
		"encode":            {Steps: 1, PerElement: 2},
		"decode":            {Steps: 1, PerElement: 2},
		"decode_preserved":  {Steps: 1, PerElement: 2},
		"reemit":            {Steps: 1, PerElement: 1},
		"inspect":           {Steps: 1},
		"release":           {Steps: 2},
		"move":              {Steps: 0},
		"copy":              {Steps: 1},
		"drop":              {Steps: 1},
		"say":               {Steps: 2},
		"teach":             {Steps: 2},
		"refer":             {Steps: 2},
		"echo":              {Steps: 2},
		"which":             {Steps: 2},
		"clarify":           {Steps: 2},
		"part":              {Steps: 2},
		"end":               {Steps: 2},
		"cancel":            {Steps: 2},
		"submit":            {Steps: 3},
		"await":             {Steps: 2},
		"all":               {Steps: 2, PerElement: 1},
		"any":               {Steps: 2, PerElement: 1},
		"count":             {Steps: 1, PerElement: 1},
		"tally":             {Steps: 2, PerElement: 1},
		"quorum":            {Steps: 1},
		"majority":          {Steps: 1},
		"unanimity":         {Steps: 1},
		"veto":              {Steps: 1},
		"plan_hedge":        {Steps: 4},
		"compose_patch":     {Steps: 1},
		"play_cue":          {Steps: 2},
		"publish":           {Steps: 2},
		"checksum":          {Steps: 2, PerElement: 1},
		"propose":           {Steps: 3},
		"commit":            {Steps: 4},
		"preview":           {Steps: 1},
		"open_writer":       {Steps: 3},
		"append_writer":     {Steps: 2},
		"finish_writer":     {Steps: 2},
		"remember":          {Steps: 2},
		"recalled":          {Steps: 2},
		"is_ready":          {Steps: 1},
		"parse":             {Steps: 2, PerElement: 1},
		"alloc":             {Steps: 1},
		"free":              {Steps: 1},
		"mount":             {Steps: 1},
	}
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
