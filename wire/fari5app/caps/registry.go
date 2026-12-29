// Package caps is the single authoritative Target Capability Registry for the
// Fari 5 Application Profile (fari.application/1). The exact same Registry
// structure drives both span-accurate target admission and machine-readable
// capability matrix JSON export.
//
// Package boundaries: wire/fari5app/caps imports only Go stdlib and wire/fari5app/ir.
package caps

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// TargetKind identifies one supported Fari 5 Application Profile target.
type TargetKind string

const (
	TargetGoApp      TargetKind = "go_app"
	TargetGoLib      TargetKind = "go_lib"
	TargetJSESM      TargetKind = "js_esm"
	TargetPython     TargetKind = "python"
	TargetErlangOTP  TargetKind = "erlang_otp"
	TargetWebUI      TargetKind = "web_ui"
	TargetSwiftUI    TargetKind = "swift_ui"
	TargetTestRunner TargetKind = "test_runner"
)

// AllTargets returns the canonical ordered list of all declared Fari 5 targets.
func AllTargets() []TargetKind {
	return []TargetKind{
		TargetGoApp,
		TargetGoLib,
		TargetJSESM,
		TargetPython,
		TargetErlangOTP,
		TargetWebUI,
		TargetSwiftUI,
		TargetTestRunner,
	}
}

// FeatureKey identifies a discrete language, runtime, or profile capability.
type FeatureKey string

const (
	FeatPureCompute    FeatureKey = "pure_compute"
	FeatBoundedLoops   FeatureKey = "bounded_loops"
	FeatCollections    FeatureKey = "collections"
	FeatPQueue         FeatureKey = "priority_queue"
	FeatArenaRef       FeatureKey = "arena_ref"
	FeatFixedPoint     FeatureKey = "fixed_point"
	FeatFloat64Profile FeatureKey = "float64_profile"
	FeatTimeDuration   FeatureKey = "time_duration"
	FeatRegex          FeatureKey = "bounded_regex"
	FeatJsonCodec      FeatureKey = "json_codec"
	FeatClosures       FeatureKey = "defunctionalized_closures"
	FeatEffectsAwait   FeatureKey = "p2_effects_await"
	FeatCheckpoints    FeatureKey = "p2_checkpoints"
	FeatActors         FeatureKey = "p3_actors"
	FeatSupervision    FeatureKey = "p3_supervision"
	FeatOrchestration  FeatureKey = "p3_orchestration"
	FeatCompensation   FeatureKey = "p3_compensation"
	FeatService        FeatureKey = "p4_service"
	FeatWorkflow       FeatureKey = "p4_workflow"
	FeatStore          FeatureKey = "p4_store"
	FeatProtocol       FeatureKey = "p4_protocol"
	FeatCLI            FeatureKey = "p4_cli"
	FeatClient         FeatureKey = "p4_client"
	FeatUIStaticSSR    FeatureKey = "p5_ui_static_ssr"
	FeatUIInteractive  FeatureKey = "p5_ui_interactive"
	FeatUIStreams      FeatureKey = "p5_ui_streams"
	FeatUICanvasSVG    FeatureKey = "p5_ui_canvas_svg"
	FeatUICSS          FeatureKey = "p5_ui_extended_css"
	FeatUISharedSubset FeatureKey = "p5_ui_shared_subset"
	FeatScenarios      FeatureKey = "p7_scenarios"
	FeatHostHandles    FeatureKey = "host_handles"
	FeatMillion8       FeatureKey = "million8"
	// FeatEvaluatorStepMeter covers aggregate evaluator charges for pure
	// calls, expressions and iterations, independent of static loop bounds.
	FeatEvaluatorStepMeter FeatureKey = "evaluator_step_meter"
)

// NumericSemantics captures exact target integer/boolean/float representation properties.
type NumericSemantics struct {
	NativeInt64      bool `json:"native_int64"`
	NativeUInt64     bool `json:"native_uint64"`
	BigIntFallback   bool `json:"bigint_fallback"`
	MaxSafeExactBits int  `json:"max_safe_exact_bits"`
	BoolIsInt        bool `json:"bool_is_int"`
}

// TargetSpec is the single authoritative specification for one compilation target.
type TargetSpec struct {
	Target              TargetKind             `json:"target"`
	Category            string                 `json:"category"`
	Description         string                 `json:"description"`
	Supported           bool                   `json:"supported"`
	Numeric             NumericSemantics       `json:"numeric"`
	Features            map[FeatureKey]bool    `json:"features"`
	AllowedTypes        map[ir.TypeKind]bool   `json:"allowed_types"`
	AllowedEffects      map[ir.EffectKind]bool `json:"allowed_effects"`
	AllowedCollOps      map[ir.CollOp]bool     `json:"allowed_collection_ops"`
	AllowedVNodes       map[ir.VNodeKind]bool  `json:"allowed_vnodes,omitempty"`
	ReservedIdentifiers []string               `json:"reserved_identifiers,omitempty"`
	Notes               string                 `json:"notes,omitempty"`
}

// Clone returns an isolated deep copy of s.
func (s TargetSpec) Clone() TargetSpec {
	out := s
	out.Features = maps.Clone(s.Features)
	out.AllowedTypes = maps.Clone(s.AllowedTypes)
	out.AllowedEffects = maps.Clone(s.AllowedEffects)
	out.AllowedCollOps = maps.Clone(s.AllowedCollOps)
	out.AllowedVNodes = maps.Clone(s.AllowedVNodes)
	out.ReservedIdentifiers = slices.Clone(s.ReservedIdentifiers)
	return out
}

// AllowsFeature reports whether s enables feat.
func (s TargetSpec) AllowsFeature(feat FeatureKey) bool {
	return s.Supported && s.Features[feat]
}

// AllowsType reports whether s admits type kind k.
func (s TargetSpec) AllowsType(k ir.TypeKind) bool {
	return s.Supported && s.AllowedTypes[k]
}

// AllowsEffectKind reports whether s admits effect kind ek.
func (s TargetSpec) AllowsEffectKind(ek ir.EffectKind) bool {
	return s.Supported && s.AllowedEffects[ek]
}

// AllowsCollOp reports whether s admits collection operation op.
func (s TargetSpec) AllowsCollOp(op ir.CollOp) bool {
	return s.Supported && s.AllowedCollOps[op]
}

// AllowsVNode reports whether s admits UI VNode kind vk.
func (s TargetSpec) AllowsVNode(vk ir.VNodeKind) bool {
	return s.Supported && s.AllowedVNodes[vk]
}

// IsReservedIdentifier reports whether ident collides with a reserved target identifier.
func (s TargetSpec) IsReservedIdentifier(ident string) bool {
	return ident != "" && slices.Contains(s.ReservedIdentifiers, ident)
}

// CapabilityMatrix is the machine-readable capability matrix exported directly from Registry.
type CapabilityMatrix struct {
	ABI           string                     `json:"abi"`
	SchemaVersion string                     `json:"schema_version"`
	Targets       []TargetSpec               `json:"targets"`
	FeatureMatrix map[string]map[string]bool `json:"feature_matrix"`
}

// Registry holds the authoritative TargetSpec definitions used for both
// compiler admission and capability matrix export.
type Registry struct {
	specs map[TargetKind]TargetSpec
}

var defaultRegistry = buildDefaultRegistry()

// Default returns the authoritative default Registry.
func Default() *Registry {
	return defaultRegistry
}

// NewRegistry returns a cloned copy of the default Registry.
func NewRegistry() *Registry {
	cloned := make(map[TargetKind]TargetSpec, len(defaultRegistry.specs))
	for k, v := range defaultRegistry.specs {
		cloned[k] = v.Clone()
	}
	return &Registry{specs: cloned}
}

// Lookup returns the TargetSpec for target, or false if unrecognized.
func (r *Registry) Lookup(target TargetKind) (TargetSpec, bool) {
	if r == nil {
		return TargetSpec{}, false
	}
	sp, ok := r.specs[target]
	if !ok {
		return TargetSpec{}, false
	}
	return sp.Clone(), true
}

// AllowsFeature reports whether target enables feat in r.
func (r *Registry) AllowsFeature(target TargetKind, feat FeatureKey) bool {
	if r == nil {
		return false
	}
	sp, ok := r.specs[target]
	return ok && sp.AllowsFeature(feat)
}

// AllowsType reports whether target admits type kind k in r.
func (r *Registry) AllowsType(target TargetKind, k ir.TypeKind) bool {
	if r == nil {
		return false
	}
	sp, ok := r.specs[target]
	return ok && sp.AllowsType(k)
}

// AllowsEffect reports whether target admits effect kind ek in r.
func (r *Registry) AllowsEffect(target TargetKind, ek ir.EffectKind) bool {
	if r == nil {
		return false
	}
	sp, ok := r.specs[target]
	return ok && sp.AllowsEffectKind(ek)
}

// Targets returns all registered targets in canonical order.
func (r *Registry) Targets() []TargetKind {
	if r == nil {
		return nil
	}
	order := AllTargets()
	out := make([]TargetKind, 0, len(r.specs))
	seen := make(map[TargetKind]bool, len(r.specs))
	for _, t := range order {
		if _, ok := r.specs[t]; ok {
			out = append(out, t)
			seen[t] = true
		}
	}
	var extra []string
	for t := range r.specs {
		if !seen[t] {
			extra = append(extra, string(t))
		}
	}
	sort.Strings(extra)
	for _, e := range extra {
		out = append(out, TargetKind(e))
	}
	return out
}

// Matrix materializes a deterministic CapabilityMatrix directly from r.
func (r *Registry) Matrix() *CapabilityMatrix {
	targets := r.Targets()
	specs := make([]TargetSpec, 0, len(targets))
	fMatrix := make(map[string]map[string]bool, len(targets))
	for _, t := range targets {
		sp, _ := r.Lookup(t)
		specs = append(specs, sp)
		row := make(map[string]bool, len(sp.Features))
		for fk, allowed := range sp.Features {
			row[string(fk)] = allowed
		}
		fMatrix[string(t)] = row
	}
	return &CapabilityMatrix{
		ABI:           ir.ABI,
		SchemaVersion: "fari5app.caps/1",
		Targets:       specs,
		FeatureMatrix: fMatrix,
	}
}

// ExportMatrixJSON exports the capability matrix as canonical formatted JSON.
func (r *Registry) ExportMatrixJSON() ([]byte, error) {
	data, err := json.MarshalIndent(r.Matrix(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// ExportMatrixJSON exports the default Registry capability matrix as JSON.
func ExportMatrixJSON() ([]byte, error) {
	return Default().ExportMatrixJSON()
}

func allCoreTypes(withFloat, withPQueue, withArena, withRuntimeHandles bool) map[ir.TypeKind]bool {
	m := map[ir.TypeKind]bool{
		ir.TypeUnit:         true,
		ir.TypeNever:        true,
		ir.TypeBool:         true,
		ir.TypeInt8:         true,
		ir.TypeInt16:        true,
		ir.TypeInt32:        true,
		ir.TypeInt64:        true,
		ir.TypeUInt8:        true,
		ir.TypeUInt16:       true,
		ir.TypeUInt32:       true,
		ir.TypeUInt64:       true,
		ir.TypeFixed:        true,
		ir.TypeTimestamp:    true,
		ir.TypeDuration:     true,
		ir.TypeUtf8:         true,
		ir.TypeBytes:        true,
		ir.TypeSeq:          true,
		ir.TypeMap:          true,
		ir.TypeSet:          true,
		ir.TypeQueue:        true,
		ir.TypeTuple:        true,
		ir.TypeRecord:       true,
		ir.TypeChoice:       true,
		ir.TypeOption:       true,
		ir.TypeResult:       true,
		ir.TypeClosure:      true,
		ir.TypeJsonValue:    true,
		ir.TypeJsonPresence: true,
		ir.TypeNamed:        true,
		ir.TypeVar:          true,
	}
	if withFloat {
		m[ir.TypeFloat64] = true
	}
	if withPQueue {
		m[ir.TypePQueue] = true
	}
	if withArena {
		m[ir.TypeArena] = true
		m[ir.TypeRef] = true
	}
	if withRuntimeHandles {
		m[ir.TypeTicket] = true
		m[ir.TypeActorRef] = true
		m[ir.TypeContinuation] = true
	}
	return m
}

func allowMillion8Types(m map[ir.TypeKind]bool) map[ir.TypeKind]bool {
	m[ir.TypeMillionID] = true
	m[ir.TypeMillion8] = true
	m[ir.TypeBandBin] = true
	m[ir.TypeLevelCode] = true
	return m
}

func allCollOps(withPQueue, withArena bool) map[ir.CollOp]bool {
	m := map[ir.CollOp]bool{
		ir.CollSeqMap:       true,
		ir.CollSeqFilter:    true,
		ir.CollSeqZip:       true,
		ir.CollSeqPartition: true,
		ir.CollSeqSort:      true,
		ir.CollSeqDistinct:  true,
		ir.CollSeqLen:       true,
		ir.CollSeqGet:       true,
		ir.CollSeqSlice:     true,
		ir.CollSeqAppend:    true,
		ir.CollSeqConcat:    true,
		ir.CollSeqReverse:   true,
		ir.CollMapNew:       true,
		ir.CollMapGet:       true,
		ir.CollMapPut:       true,
		ir.CollMapDelete:    true,
		ir.CollMapHas:       true,
		ir.CollMapKeys:      true,
		ir.CollMapEntries:   true,
		ir.CollMapLen:       true,
		ir.CollSetNew:       true,
		ir.CollSetAdd:       true,
		ir.CollSetRemove:    true,
		ir.CollSetHas:       true,
		ir.CollSetUnion:     true,
		ir.CollSetIntersect: true,
		ir.CollSetDiff:      true,
		ir.CollSetItems:     true,
		ir.CollSetLen:       true,
		ir.CollQueueNew:     true,
		ir.CollQueuePush:    true,
		ir.CollQueuePop:     true,
		ir.CollQueuePeek:    true,
		ir.CollQueueLen:     true,
	}
	if withPQueue {
		m[ir.CollPQueueNew] = true
		m[ir.CollPQueuePush] = true
		m[ir.CollPQueuePop] = true
		m[ir.CollPQueuePeek] = true
		m[ir.CollPQueueLen] = true
	}
	if withArena {
		m[ir.CollArenaNew] = true
		m[ir.CollArenaAlloc] = true
		m[ir.CollArenaGet] = true
		m[ir.CollArenaSet] = true
		m[ir.CollArenaLen] = true
	}
	return m
}

func fullWebVNodes() map[ir.VNodeKind]bool {
	return map[ir.VNodeKind]bool{
		ir.VNodeElement:     true,
		ir.VNodeText:        true,
		ir.VNodeBoundText:   true,
		ir.VNodeIf:          true,
		ir.VNodeKeyedEach:   true,
		ir.VNodeVirtualList: true,
		ir.VNodeTable:       true,
		ir.VNodeDialog:      true,
		ir.VNodeForm:        true,
		ir.VNodeSVG:         true,
		ir.VNodeCanvas:      true,
		ir.VNodeComponent:   true,
	}
}

func swiftSharedVNodes() map[ir.VNodeKind]bool {
	return map[ir.VNodeKind]bool{
		ir.VNodeElement:   true,
		ir.VNodeText:      true,
		ir.VNodeBoundText: true,
		ir.VNodeIf:        true,
		ir.VNodeKeyedEach: true,
		ir.VNodeTable:     true,
		ir.VNodeDialog:    true,
		ir.VNodeForm:      true,
		ir.VNodeComponent: true,
	}
}

func buildDefaultRegistry() *Registry {
	goReserved := []string{"break", "case", "chan", "const", "continue", "default", "defer", "else", "fallthrough", "for", "func", "go", "goto", "if", "import", "interface", "map", "package", "range", "return", "select", "struct", "switch", "type", "var"}
	jsReserved := []string{"__proto__", "constructor", "prototype", "arguments", "eval", "await", "class", "delete", "export", "import", "yield"}
	pyReserved := []string{"__class__", "__dict__", "__import__", "async", "await", "class", "def", "del", "eval", "exec", "from", "global", "import", "lambda", "nonlocal", "pass", "raise", "with", "yield"}
	erlReserved := []string{"after", "and", "andalso", "band", "begin", "bnot", "bor", "bsl", "bsr", "bxor", "case", "catch", "cond", "div", "end", "fun", "if", "let", "not", "of", "or", "orelse", "receive", "rem", "try", "when", "xor"}
	swiftReserved := []string{"actor", "associatedtype", "class", "deinit", "enum", "extension", "fileprivate", "func", "import", "init", "inout", "internal", "let", "open", "operator", "private", "protocol", "public", "rethrows", "static", "struct", "subscript", "typealias", "var"}

	goAppTypes := allowMillion8Types(allCoreTypes(true, true, true, true))
	goAppTypes[ir.TypeChannel] = true

	testTypes := allowMillion8Types(allCoreTypes(true, true, true, true))
	testTypes[ir.TypeChannel] = true

	specs := map[TargetKind]TargetSpec{
		TargetGoApp: {
			Target:      TargetGoApp,
			Category:    "native_app",
			Description: "Full Fari 5 Go application target (P1-P6: state machines, effects, actors, services, stores, SSR UI)",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: true, NativeUInt64: true, MaxSafeExactBits: 64},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: true,
				FeatArenaRef: true, FeatFixedPoint: true, FeatFloat64Profile: true, FeatTimeDuration: true,
				FeatRegex: true, FeatJsonCodec: true, FeatClosures: true,
				FeatEffectsAwait: true, FeatCheckpoints: true,
				FeatActors: true, FeatSupervision: true, FeatOrchestration: true, FeatCompensation: true,
				FeatService: true, FeatWorkflow: true, FeatStore: true, FeatProtocol: true, FeatCLI: true, FeatClient: true,
				FeatUIStaticSSR: true, FeatUIInteractive: true, FeatUIStreams: true, FeatUICanvasSVG: true, FeatUICSS: true, FeatUISharedSubset: true,
				FeatScenarios: false, FeatHostHandles: false, FeatMillion8: true,
			},
			AllowedTypes: goAppTypes,
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true, ir.EffAwait: true, ir.EffClock: true, ir.EffRand: true,
				ir.EffStore: true, ir.EffSpawn: true, ir.EffSend: true, ir.EffSupervise: true,
				ir.EffCompensate: true, ir.EffCheckpoint: true, ir.EffPresent: true, ir.EffStream: true, ir.EffExternal: true,
			},
			AllowedCollOps:      allCollOps(true, true),
			AllowedVNodes:       fullWebVNodes(),
			ReservedIdentifiers: goReserved,
		},
		TargetGoLib: {
			Target:      TargetGoLib,
			Category:    "pure_lib",
			Description: "Pure bounded Go library target (no live effects, actors, stores, or UI)",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: true, NativeUInt64: true, MaxSafeExactBits: 64},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: true,
				FeatArenaRef: true, FeatFixedPoint: true, FeatFloat64Profile: true, FeatTimeDuration: true,
				FeatRegex: true, FeatJsonCodec: true, FeatClosures: true,
				FeatProtocol:     true,
				FeatEffectsAwait: false, FeatCheckpoints: false,
				FeatActors: false, FeatSupervision: false, FeatOrchestration: false, FeatCompensation: false,
				FeatService: false, FeatWorkflow: false, FeatStore: false, FeatCLI: false, FeatClient: false,
				FeatUIStaticSSR: false, FeatUIInteractive: false, FeatUIStreams: false, FeatUICanvasSVG: false, FeatUICSS: false, FeatUISharedSubset: false,
				FeatScenarios: false, FeatHostHandles: false, FeatMillion8: true,
			},
			AllowedTypes: allowMillion8Types(allCoreTypes(true, true, true, false)),
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true,
			},
			AllowedCollOps:      allCollOps(true, true),
			ReservedIdentifiers: goReserved,
		},
		TargetJSESM: {
			Target:      TargetJSESM,
			Category:    "portable_esm",
			Description: "Portable ES module & TypeScript declaration target (pure bounded computation)",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: false, NativeUInt64: false, BigIntFallback: true, MaxSafeExactBits: 53},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: true,
				FeatArenaRef: true, FeatFixedPoint: true, FeatFloat64Profile: true, FeatTimeDuration: true,
				FeatRegex: true, FeatJsonCodec: true, FeatClosures: true,
				FeatEffectsAwait: false, FeatCheckpoints: false,
				FeatActors: false, FeatSupervision: false, FeatOrchestration: false, FeatCompensation: false,
				FeatService: false, FeatWorkflow: false, FeatStore: false, FeatProtocol: false, FeatCLI: false, FeatClient: false,
				FeatUIStaticSSR: false, FeatUIInteractive: false, FeatUIStreams: false, FeatUICanvasSVG: false, FeatUICSS: false, FeatUISharedSubset: false,
				FeatScenarios: false, FeatHostHandles: false, FeatMillion8: false,
			},
			AllowedTypes: allCoreTypes(true, true, true, false),
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true,
			},
			AllowedCollOps:      allCollOps(true, true),
			ReservedIdentifiers: jsReserved,
			Notes:               "Int64/UInt64 emit BigInt to preserve exact 64-bit arithmetic outside IEEE-754 safe integer range.",
		},
		TargetPython: {
			Target:      TargetPython,
			Category:    "portable_py",
			Description: "Portable Python 3 module target (pure bounded computation)",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: true, NativeUInt64: true, BigIntFallback: true, MaxSafeExactBits: 64, BoolIsInt: true},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: true,
				FeatArenaRef: true, FeatFixedPoint: true, FeatFloat64Profile: true, FeatTimeDuration: true,
				FeatRegex: true, FeatJsonCodec: true, FeatClosures: true,
				FeatEffectsAwait: false, FeatCheckpoints: false,
				FeatActors: false, FeatSupervision: false, FeatOrchestration: false, FeatCompensation: false,
				FeatService: false, FeatWorkflow: false, FeatStore: false, FeatProtocol: false, FeatCLI: false, FeatClient: false,
				FeatUIStaticSSR: false, FeatUIInteractive: false, FeatUIStreams: false, FeatUICanvasSVG: false, FeatUICSS: false, FeatUISharedSubset: false,
				FeatScenarios: false, FeatHostHandles: false, FeatMillion8: false,
			},
			AllowedTypes: allCoreTypes(true, true, true, false),
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true,
			},
			AllowedCollOps:      allCollOps(true, true),
			ReservedIdentifiers: pyReserved,
		},
		TargetErlangOTP: {
			Target:      TargetErlangOTP,
			Category:    "beam_otp",
			Description: "Erlang/OTP BEAM target (pure subset, P2 transitions/checkpoints, P3 actors/supervision/quorum/protocols)",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: true, NativeUInt64: true, BigIntFallback: true, MaxSafeExactBits: 64},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: true,
				FeatArenaRef: true, FeatFixedPoint: true, FeatFloat64Profile: false, FeatTimeDuration: true,
				FeatRegex: false, FeatJsonCodec: true, FeatClosures: true,
				FeatEffectsAwait: true, FeatCheckpoints: true,
				FeatActors: true, FeatSupervision: true, FeatOrchestration: true, FeatCompensation: true,
				FeatProtocol: true,
				FeatService:  false, FeatWorkflow: false, FeatStore: false, FeatCLI: false, FeatClient: false,
				FeatUIStaticSSR: false, FeatUIInteractive: false, FeatUIStreams: false, FeatUICanvasSVG: false, FeatUICSS: false, FeatUISharedSubset: false,
				FeatScenarios: false, FeatHostHandles: false, FeatMillion8: false,
			},
			AllowedTypes: allCoreTypes(false, true, true, true),
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true, ir.EffAwait: true, ir.EffClock: true,
				ir.EffSpawn: true, ir.EffSend: true, ir.EffSupervise: true,
				ir.EffCompensate: true, ir.EffCheckpoint: true, ir.EffExternal: true,
			},
			AllowedCollOps:      allCollOps(true, true),
			ReservedIdentifiers: erlReserved,
			Notes:               "Operations admitted individually: Float64, regex, HTTP/DB services, and UI are rejected.",
		},
		TargetWebUI: {
			Target:      TargetWebUI,
			Category:    "web_ui",
			Description: "Full-stack reactive Web UI target (static SSR + opt-in interactive patches, SVG/Canvas, SSE/WS, extended CSS)",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: false, NativeUInt64: false, BigIntFallback: true, MaxSafeExactBits: 53},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: false,
				FeatArenaRef: false, FeatFixedPoint: true, FeatFloat64Profile: true, FeatTimeDuration: true,
				FeatRegex: true, FeatJsonCodec: true, FeatClosures: true,
				FeatEffectsAwait: false, FeatCheckpoints: false,
				FeatActors: false, FeatSupervision: false, FeatOrchestration: false, FeatCompensation: false,
				FeatService: false, FeatWorkflow: false, FeatStore: false, FeatProtocol: false, FeatCLI: false, FeatClient: false,
				FeatUIStaticSSR: true, FeatUIInteractive: true, FeatUIStreams: true, FeatUICanvasSVG: true, FeatUICSS: true, FeatUISharedSubset: true,
				FeatScenarios: false, FeatHostHandles: false, FeatMillion8: false,
			},
			AllowedTypes: func() map[ir.TypeKind]bool {
				m := allCoreTypes(true, false, false, false)
				m[ir.TypeChannel] = true
				return m
			}(),
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true, ir.EffPresent: true, ir.EffStream: true, ir.EffClock: true,
			},
			AllowedCollOps:      allCollOps(false, false),
			AllowedVNodes:       fullWebVNodes(),
			ReservedIdentifiers: jsReserved,
		},
		TargetSwiftUI: {
			Target:      TargetSwiftUI,
			Category:    "native_ui",
			Description: "SwiftUI shared view subset target (explicitly bounded to shared component/form/table/dialog views)",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: true, NativeUInt64: true, MaxSafeExactBits: 64},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: false,
				FeatArenaRef: false, FeatFixedPoint: true, FeatFloat64Profile: true, FeatTimeDuration: true,
				FeatRegex: false, FeatJsonCodec: true, FeatClosures: true,
				FeatEffectsAwait: false, FeatCheckpoints: false,
				FeatActors: false, FeatSupervision: false, FeatOrchestration: false, FeatCompensation: false,
				FeatService: false, FeatWorkflow: false, FeatStore: false, FeatProtocol: false, FeatCLI: false, FeatClient: false,
				FeatUIStaticSSR: true, FeatUIInteractive: true, FeatUIStreams: false, FeatUICanvasSVG: false, FeatUICSS: false, FeatUISharedSubset: true,
				FeatScenarios: false, FeatHostHandles: false, FeatMillion8: false,
			},
			AllowedTypes: allCoreTypes(true, false, false, false),
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true, ir.EffPresent: true,
			},
			AllowedCollOps:      allCollOps(false, false),
			AllowedVNodes:       swiftSharedVNodes(),
			ReservedIdentifiers: swiftReserved,
			Notes:               "Restricted to the shared view subset: virtual lists, raw SVG/Canvas, SSE/WS streams, and extended CSS are rejected.",
		},
		TargetTestRunner: {
			Target:      TargetTestRunner,
			Category:    "test_harness",
			Description: "Offline P7 scenario, property, shrinking, virtual-clock, fault-injection, and differential test runner",
			Supported:   true,
			Numeric:     NumericSemantics{NativeInt64: true, NativeUInt64: true, MaxSafeExactBits: 64},
			Features: map[FeatureKey]bool{
				FeatPureCompute: true, FeatBoundedLoops: true, FeatCollections: true, FeatPQueue: true,
				FeatArenaRef: true, FeatFixedPoint: true, FeatFloat64Profile: true, FeatTimeDuration: true,
				FeatRegex: true, FeatJsonCodec: true, FeatClosures: true,
				FeatEffectsAwait: true, FeatCheckpoints: true,
				FeatActors: true, FeatSupervision: true, FeatOrchestration: true, FeatCompensation: true,
				FeatService: true, FeatWorkflow: true, FeatStore: true, FeatProtocol: true, FeatCLI: true, FeatClient: true,
				FeatUIStaticSSR: true, FeatUIInteractive: true, FeatUIStreams: true, FeatUICanvasSVG: true, FeatUICSS: true, FeatUISharedSubset: true,
				FeatScenarios: true, FeatHostHandles: false, FeatMillion8: true,
			},
			AllowedTypes: testTypes,
			AllowedEffects: map[ir.EffectKind]bool{
				ir.EffPure: true, ir.EffFail: true, ir.EffAwait: true, ir.EffClock: true, ir.EffRand: true,
				ir.EffStore: true, ir.EffSpawn: true, ir.EffSend: true, ir.EffSupervise: true,
				ir.EffCompensate: true, ir.EffCheckpoint: true, ir.EffPresent: true, ir.EffStream: true, ir.EffExternal: true,
			},
			AllowedCollOps: allCollOps(true, true),
			AllowedVNodes:  fullWebVNodes(),
			Notes:          "Runs strictly offline with virtual clocks and deterministic fault injection; zero live host side effects.",
		},
	}

	// Report a definite answer even for generated targets. The meter belongs
	// to the test runner's reference evaluation, including differential runs.
	for target, spec := range specs {
		spec.Features[FeatEvaluatorStepMeter] = target == TargetTestRunner
	}
	return &Registry{specs: specs}
}
