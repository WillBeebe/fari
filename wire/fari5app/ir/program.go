package ir

// Default conformance profile ceilings for fari.application/1.
const (
	DefaultMaxLoopSteps      uint64 = 65536
	DefaultMaxAllocBytes     uint64 = 64 << 20
	DefaultMaxCallDepth      int    = 64
	DefaultMaxTypeNodes      int    = 65536
	DefaultMaxActors         int    = 256
	DefaultMaxPendingTickets int    = 1024
	DefaultMaxFixedScale     uint8  = 18
)

// Profile configures bounded resource limits and opt-in language profiles (e.g. Float64).
type Profile struct {
	Name                           string        `json:"name"`
	Target                         string        `json:"target,omitempty"`
	MaxLoopSteps                   uint64        `json:"max_loop_steps"`
	MaxAllocBytes                  uint64        `json:"max_alloc_bytes"`
	MaxCallDepth                   int           `json:"max_call_depth"`
	MaxTypeNodes                   int           `json:"max_type_nodes"`
	MaxActors                      int           `json:"max_actors"`
	MaxPendingTickets              int           `json:"max_pending_tickets"`
	AllowFloat64                   bool          `json:"allow_float64,omitempty"`
	Float64                        Float64Policy `json:"float64,omitempty"`
	RequireSerializableCheckpoints bool          `json:"require_serializable_checkpoints"`
}

// DefaultProfile returns the standard deterministic bounded application profile.
func DefaultProfile() Profile {
	return Profile{
		Name:                           "fari5app-default",
		MaxLoopSteps:                   DefaultMaxLoopSteps,
		MaxAllocBytes:                  DefaultMaxAllocBytes,
		MaxCallDepth:                   DefaultMaxCallDepth,
		MaxTypeNodes:                   DefaultMaxTypeNodes,
		MaxActors:                      DefaultMaxActors,
		MaxPendingTickets:              DefaultMaxPendingTickets,
		AllowFloat64:                   false,
		Float64:                        DefaultFloat64Policy(),
		RequireSerializableCheckpoints: true,
	}
}

// ImportPin pins a dependency module by source and interface digests.
type ImportPin struct {
	Module          string `json:"module"`
	InterfaceDigest string `json:"interface_digest"`
	SourceDigest    string `json:"source_digest,omitempty"`
	Span            Span   `json:"span,omitempty"`
}

// TypeDecl declares a named type alias, opaque type, record, choice, or arena.
type TypeDecl struct {
	Name   string   `json:"name"`
	Export bool     `json:"export,omitempty"`
	Opaque bool     `json:"opaque,omitempty"`
	Params []string `json:"params,omitempty"`
	Body   *Type    `json:"body"`
	Span   Span     `json:"span,omitempty"`
}

// ParamDecl declares a typed parameter for a function or closure.
type ParamDecl struct {
	Name string `json:"name"`
	Type *Type  `json:"type"`
	Span Span   `json:"span,omitempty"`
}

// FuncDecl declares a pure or effectful function in a Fari 5 application program.
type FuncDecl struct {
	Name       string      `json:"name"`
	Export     bool        `json:"export,omitempty"`
	IsDecision bool        `json:"is_decision,omitempty"`
	Params     []ParamDecl `json:"params,omitempty"`
	Return     *Type       `json:"return"`
	Effects    EffectRow   `json:"effects,omitempty"`
	Body       *Expr       `json:"body"`
	MaxWork    uint64      `json:"max_work,omitempty"`
	Span       Span        `json:"span,omitempty"`
}

// Program is the unified checked intermediate representation for `fari.application/1`.
type Program struct {
	ABI          string            `json:"abi"`
	Edition      string            `json:"edition"`
	Module       string            `json:"module"`
	Source       *SourceFile       `json:"source,omitempty"`
	Profile      Profile           `json:"profile"`
	Imports      []ImportPin       `json:"imports,omitempty"`
	Types        []TypeDecl        `json:"types,omitempty"`
	Functions    []FuncDecl        `json:"functions,omitempty"`
	Effects      []EffectDecl      `json:"effects,omitempty"`
	StateMachine *StateMachineSpec `json:"state_machine,omitempty"`
	Actors       []ActorDecl       `json:"actors,omitempty"`
	Supervisors  []SupervisorSpec  `json:"supervisors,omitempty"`
	Services     []ServiceSpec     `json:"services,omitempty"`
	Workflows    []WorkflowSpec    `json:"workflows,omitempty"`
	Stores       []StoreSpec       `json:"stores,omitempty"`
	Protocols    []ProtocolSpec    `json:"protocols,omitempty"`
	CLIs         []CLISpec         `json:"clis,omitempty"`
	Clients      []ClientSpec      `json:"clients,omitempty"`
	UIs          []UISpec          `json:"uis,omitempty"`
	Scenarios    []ScenarioSpec    `json:"scenarios,omitempty"`
	Properties   []PropertySpec    `json:"properties,omitempty"`
	Generators   []GeneratorSpec   `json:"generators,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// NewProgram constructs an initialized fari.application/1 Program with DefaultProfile.
func NewProgram(module string) *Program {
	return &Program{
		ABI:     ABI,
		Edition: Edition,
		Module:  module,
		Profile: DefaultProfile(),
	}
}

// LookupType finds a declared type by name.
func (p *Program) LookupType(name string) *TypeDecl {
	if p == nil {
		return nil
	}
	for i := range p.Types {
		if p.Types[i].Name == name {
			return &p.Types[i]
		}
	}
	return nil
}

// LookupFunc finds a declared function by name.
func (p *Program) LookupFunc(name string) *FuncDecl {
	if p == nil {
		return nil
	}
	for i := range p.Functions {
		if p.Functions[i].Name == name {
			return &p.Functions[i]
		}
	}
	return nil
}

// LookupEffect finds a declared effect by name.
func (p *Program) LookupEffect(name string) *EffectDecl {
	if p == nil {
		return nil
	}
	for i := range p.Effects {
		if p.Effects[i].Name == name {
			return &p.Effects[i]
		}
	}
	return nil
}

// LookupActor finds a declared actor by name.
func (p *Program) LookupActor(name string) *ActorDecl {
	if p == nil {
		return nil
	}
	for i := range p.Actors {
		if p.Actors[i].Name == name {
			return &p.Actors[i]
		}
	}
	return nil
}

// LookupStore finds a declared store by name.
func (p *Program) LookupStore(name string) *StoreSpec {
	if p == nil {
		return nil
	}
	for i := range p.Stores {
		if p.Stores[i].Name == name {
			return &p.Stores[i]
		}
	}
	return nil
}

// LookupService finds a declared service by name.
func (p *Program) LookupService(name string) *ServiceSpec {
	if p == nil {
		return nil
	}
	for i := range p.Services {
		if p.Services[i].Name == name {
			return &p.Services[i]
		}
	}
	return nil
}
