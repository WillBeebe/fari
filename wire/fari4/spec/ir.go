package spec

// ModuleIR is the explicit, checked, left-to-right ANF core intermediate form
// (Chapter 02 & Chapter 09). All hidden copies, drops, moves, coercions, and
// instantiation arguments are explicit so Recheck can verify it without inference.
type ModuleIR struct {
	Module     string
	Source     *SourceFile
	Profile    Profile
	Types      []TypeDefIR
	Records    []RecordDefIR
	Choices    []ChoiceDefIR
	Protocols  []ProtocolDefIR
	Inputs     []InputDefIR
	Refrains   []RefrainIR
	TopLevel   []ExprIR
	Phrases    map[string][]string
	Proofs     []ProofCert
	Interface  Interface
	Explain    ExplainReport
	Admission  AdmissionReport
	CallGraph  map[string][]string
	CodecDescs []CodecDescriptor
}

type TypeDefIR struct {
	Export  bool
	Opaque  bool
	ID      NominalID
	Params  []Binder
	Body    Type
	Derives map[PredicateKind]bool
	Span    Span
}

type RecordDefIR struct {
	Export  bool
	ID      NominalID
	Params  []Binder
	Derives map[PredicateKind]bool
	Fields  []FieldIR
	Use     UseDiscipline
	Span    Span
}

type FieldIR struct {
	Name    string
	Type    Type
	FieldID uint32
	Span    Span
}

type ChoiceDefIR struct {
	Export   bool
	ID       NominalID
	Params   []Binder
	Derives  map[PredicateKind]bool
	Variants []VariantIR
	Use      UseDiscipline
	IsGADT   bool
	Span     Span
}

type VariantIR struct {
	Name    string
	Tag     uint32
	Fields  []FieldIR
	RetArgs []StaticVal // explicit GADT index refinements matching ChoiceDefIR.Params
	Exist   []Binder    // hidden constructor existentials
	Span    Span
}

type ProtocolDefIR struct {
	Export      bool
	ID          NominalID
	Params      []Binder
	Roles       []string
	Transitions []ProtocolTransitionIR
	Terminals   []string
	Span        Span
}

type ProtocolTransitionIR struct {
	From     string
	Deadline bool
	Sender   string
	Receiver string
	Act      string
	Payload  Type
	CodecID  string
	RefLabel string
	To       string
	Span     Span
}

type InputDefIR struct {
	Name    string
	Type    Type
	Default ExprIR
	Span    Span
}

type ParamIR struct {
	Name string
	Type Type
	Span Span
}

type RefrainIR struct {
	Export      bool
	IsDecision  bool
	Name        string
	Params      []Binder
	Where       []Predicate
	Args        []ParamIR
	Ret         Type
	Effects     EffectRow
	Depth       *uint64
	Body        ExprIR
	Exits       ExitMap
	Cost        CostSummary
	Control     ControlSummary
	IsRecursive bool
	LocalCost   uint64
	Branching   uint64
	Fallback    uint64
	Span        Span
}

// ExprIR is an explicit ANF / let-calculus core expression.
type ExprIR interface {
	exprIRNode()
	IRType() Type
	IRSpan() Span
}

// ConstKind classifies core literal constants.
type ConstKind uint8

const (
	ConstUnit ConstKind = iota
	ConstBool
	ConstInt
	ConstString
	ConstBytes
	ConstGlyphWord
)

type IRConst struct {
	Kind   ConstKind
	Bool   bool
	Uint   uint64
	Dim    Dim
	Str    string
	Bytes  []byte
	Glyphs []uint16
	Type   Type
	Span   Span
}

func (*IRConst) exprIRNode()    {}
func (e *IRConst) IRType() Type { return e.Type }
func (e *IRConst) IRSpan() Span { return e.Span }

type IRVar struct {
	Name   string
	Origin OriginID
	Type   Type
	Span   Span
}

func (*IRVar) exprIRNode()    {}
func (e *IRVar) IRType() Type { return e.Type }
func (e *IRVar) IRSpan() Span { return e.Span }

type IRMove struct {
	Name   string
	Origin OriginID
	Type   Type
	Span   Span
}

func (*IRMove) exprIRNode()    {}
func (e *IRMove) IRType() Type { return e.Type }
func (e *IRMove) IRSpan() Span { return e.Span }

type IRCopy struct {
	Name string
	Type Type
	Span Span
}

func (*IRCopy) exprIRNode()    {}
func (e *IRCopy) IRType() Type { return e.Type }
func (e *IRCopy) IRSpan() Span { return e.Span }

type IRDrop struct {
	Name   string
	Origin OriginID
	Type   Type
	Span   Span
}

func (*IRDrop) exprIRNode()    {}
func (e *IRDrop) IRType() Type { return e.Type }
func (e *IRDrop) IRSpan() Span { return e.Span }

type IRLet struct {
	Name   string
	Origin OriginID
	BindTy Type
	Value  ExprIR
	Body   ExprIR
	Type   Type
	Span   Span
}

func (*IRLet) exprIRNode()    {}
func (e *IRLet) IRType() Type { return e.Type }
func (e *IRLet) IRSpan() Span { return e.Span }

type IRSeq struct {
	Steps []ExprIR
	Type  Type
	Span  Span
}

func (*IRSeq) exprIRNode()    {}
func (e *IRSeq) IRType() Type { return e.Type }
func (e *IRSeq) IRSpan() Span { return e.Span }

type IRTuple struct {
	Elems []ExprIR
	Type  Type
	Span  Span
}

func (*IRTuple) exprIRNode()    {}
func (e *IRTuple) IRType() Type { return e.Type }
func (e *IRTuple) IRSpan() Span { return e.Span }

type IRList struct {
	Elems []ExprIR
	Type  Type
	Span  Span
}

func (*IRList) exprIRNode()    {}
func (e *IRList) IRType() Type { return e.Type }
func (e *IRList) IRSpan() Span { return e.Span }

type IRRecord struct {
	Nominal *NominalID
	Fields  []IRFieldVal
	Type    Type
	Span    Span
}

type IRFieldVal struct {
	Name  string
	Value ExprIR
}

func (*IRRecord) exprIRNode()    {}
func (e *IRRecord) IRType() Type { return e.Type }
func (e *IRRecord) IRSpan() Span { return e.Span }

type IRCtor struct {
	Choice  NominalID
	Variant string
	Tag     uint32
	Args    []ExprIR
	Type    Type
	Span    Span
}

func (*IRCtor) exprIRNode()    {}
func (e *IRCtor) IRType() Type { return e.Type }
func (e *IRCtor) IRSpan() Span { return e.Span }

type IRField struct {
	Target ExprIR
	Field  string
	Type   Type
	Span   Span
}

func (*IRField) exprIRNode()    {}
func (e *IRField) IRType() Type { return e.Type }
func (e *IRField) IRSpan() Span { return e.Span }

type IRCase struct {
	Scrutinees []ExprIR
	Arms       []IRCaseArm
	Type       Type
	Span       Span
}

type IRCaseArm struct {
	Patterns []Pattern
	Guard    ExprIR
	Bindings []IRPatBind
	Body     ExprIR
	Dropped  []OriginID
	IsRest   bool
	Span     Span
}

type IRPatBind struct {
	Name   string
	Origin OriginID
	Type   Type
}

func (*IRCase) exprIRNode()    {}
func (e *IRCase) IRType() Type { return e.Type }
func (e *IRCase) IRSpan() Span { return e.Span }

type IRIf struct {
	Cond ExprIR
	Then ExprIR
	Else ExprIR
	Type Type
	Span Span
}

func (*IRIf) exprIRNode()    {}
func (e *IRIf) IRType() Type { return e.Type }
func (e *IRIf) IRSpan() Span { return e.Span }

type IRApply struct {
	Callee   ExprIR // nil when calling a named top-level refrain in FnName
	FnName   string
	TypeArgs []StaticVal
	Args     []ExprIR
	Effects  EffectRow
	ProofIDs []string
	Type     Type
	Span     Span
}

func (*IRApply) exprIRNode()    {}
func (e *IRApply) IRType() Type { return e.Type }
func (e *IRApply) IRSpan() Span { return e.Span }

type IRPrim struct {
	Op       string
	TypeArgs []StaticVal
	Args     []ExprIR
	Effects  EffectRow
	ProofIDs []string
	Type     Type
	Span     Span
}

func (*IRPrim) exprIRNode()    {}
func (e *IRPrim) IRType() Type { return e.Type }
func (e *IRPrim) IRSpan() Span { return e.Span }

type IRClosure struct {
	Once     bool
	Params   []ParamIR
	Captures []IRCapture
	Body     ExprIR
	Effects  EffectRow
	Type     Type
	Span     Span
}

type IRCapture struct {
	Name   string
	Origin OriginID
	Move   bool
	Type   Type
}

func (*IRClosure) exprIRNode()    {}
func (e *IRClosure) IRType() Type { return e.Type }
func (e *IRClosure) IRSpan() Span { return e.Span }

type IRPack struct {
	Witness StaticVal
	Value   ExprIR
	ProofID string
	Type    Type
	Span    Span
}

func (*IRPack) exprIRNode()    {}
func (e *IRPack) IRType() Type { return e.Type }
func (e *IRPack) IRSpan() Span { return e.Span }

type IROpen struct {
	Target  ExprIR
	Skolem  string
	Binding string
	Origin  OriginID
	Body    ExprIR
	Type    Type
	Span    Span
}

func (*IROpen) exprIRNode()    {}
func (e *IROpen) IRType() Type { return e.Type }
func (e *IROpen) IRSpan() Span { return e.Span }

type IRHandle struct {
	Body    ExprIR
	ErrVar  string
	ErrOrig OriginID
	Codes   []string
	Handler ExprIR
	Type    Type
	Span    Span
}

func (*IRHandle) exprIRNode()    {}
func (e *IRHandle) IRType() Type { return e.Type }
func (e *IRHandle) IRSpan() Span { return e.Span }

type IREncore struct {
	Retries uint64
	Body    ExprIR
	ErrVar  string
	Handler ExprIR
	Type    Type
	Span    Span
}

func (*IREncore) exprIRNode()    {}
func (e *IREncore) IRType() Type { return e.Type }
func (e *IREncore) IRSpan() Span { return e.Span }

type IRRepeat struct {
	Label string
	Count uint64
	Body  ExprIR
	Type  Type
	Span  Span
}

func (*IRRepeat) exprIRNode()    {}
func (e *IRRepeat) IRType() Type { return e.Type }
func (e *IRRepeat) IRSpan() Span { return e.Span }

type IRUsing struct {
	Name   string
	Origin OriginID
	Slot   int
	Value  ExprIR
	Body   ExprIR
	Type   Type
	Span   Span
}

func (*IRUsing) exprIRNode()    {}
func (e *IRUsing) IRType() Type { return e.Type }
func (e *IRUsing) IRSpan() Span { return e.Span }

type IRScope struct {
	Scope  ScopeID
	Issuer ExprIR
	Body   ExprIR
	Type   Type
	Span   Span
}

func (*IRScope) exprIRNode()    {}
func (e *IRScope) IRType() Type { return e.Type }
func (e *IRScope) IRSpan() Span { return e.Span }

type IRReturn struct {
	Value ExprIR
	Type  Type
	Span  Span
}

func (*IRReturn) exprIRNode()    {}
func (e *IRReturn) IRType() Type { return e.Type }
func (e *IRReturn) IRSpan() Span { return e.Span }

type IRBreak struct {
	Label string
	Type  Type
	Span  Span
}

func (*IRBreak) exprIRNode()    {}
func (e *IRBreak) IRType() Type { return e.Type }
func (e *IRBreak) IRSpan() Span { return e.Span }

type IRFail struct {
	Code    string
	Message ExprIR
	Payload ExprIR
	Type    Type
	Span    Span
}

func (*IRFail) exprIRNode()    {}
func (e *IRFail) IRType() Type { return e.Type }
func (e *IRFail) IRSpan() Span { return e.Span }

type IRAbort struct {
	Reason string
	Type   Type
	Span   Span
}

func (*IRAbort) exprIRNode()    {}
func (e *IRAbort) IRType() Type { return e.Type }
func (e *IRAbort) IRSpan() Span { return e.Span }

type IRCoerce struct {
	Value ExprIR
	From  Type
	To    Type
	Span  Span
}

func (*IRCoerce) exprIRNode()    {}
func (e *IRCoerce) IRType() Type { return e.To }
func (e *IRCoerce) IRSpan() Span { return e.Span }

type IRFrameSend struct {
	Target   string
	Circuit  ScopeID
	Sender   string
	Kind     string
	Glyphs   []uint16
	Payload  ExprIR
	Ref      string
	FrameID  string
	SpentAns OriginID
	NewAns   OriginID
	SpentTil OriginID
	NewTil   OriginID
	Type     Type
	Span     Span
}

func (*IRFrameSend) exprIRNode()    {}
func (e *IRFrameSend) IRType() Type { return e.Type }
func (e *IRFrameSend) IRSpan() Span { return e.Span }

type IRServe struct {
	Route string
	Value ExprIR
	Type  Type
	Span  Span
}

func (*IRServe) exprIRNode()    {}
func (e *IRServe) IRType() Type { return e.Type }
func (e *IRServe) IRSpan() Span { return e.Span }

// CodecDescriptor is a frozen canonical codec identity (Chapter 06).
type CodecDescriptor struct {
	Family     string            `json:"family"` // Packed1, legacy_bool, legacy_uint, legacy_ascii, nectere_grammar
	Version    string            `json:"version"`
	TypeName   string            `json:"type_name"`
	Carrier    string            `json:"carrier"` // bytes, nibbles, tokens
	Canonical  bool              `json:"canonical"`
	MinUnits   uint64            `json:"min_units"`
	MaxUnits   uint64            `json:"max_units"`
	Digest     string            `json:"digest"` // SHA-256 under fari/codec/1
	FieldOrder []string          `json:"field_order,omitempty"`
	Tags       map[uint32]string `json:"tags,omitempty"`
}

// ExportedSig is the frozen normalized contract of one exported refrain/decision (Chapter 09).
type ExportedSig struct {
	Name        string            `json:"name"`
	IsDecision  bool              `json:"is_decision,omitempty"`
	Binders     []string          `json:"binders,omitempty"`
	Constraints []string          `json:"constraints,omitempty"`
	Inputs      []string          `json:"inputs"`
	Output      string            `json:"output"`
	Effects     string            `json:"effects"`
	ClosureUse  string            `json:"closure_use,omitempty"`
	Authority   []string          `json:"authority,omitempty"`
	Control     string            `json:"control,omitempty"`
	Cost        map[string]string `json:"cost,omitempty"`
	CodecRefs   []string          `json:"codec_refs,omitempty"`
	Target      TargetKind        `json:"target,omitempty"`
}

// Interface holds the frozen semantic contract and four independent identities (Chapter 09).
type Interface struct {
	Module          string            `json:"module"`
	SourceDigest    string            `json:"source_digest"`
	TypeDigests     map[string]string `json:"type_digests"`
	InterfaceDigest string            `json:"interface_digest"`
	CodecDigests    map[string]string `json:"codec_digests"`
	ProfileName     string            `json:"profile_name"`
	Exports         []ExportedSig     `json:"exports"`
}

// AdmissionReport records target admission and proof verification outcomes.
type AdmissionReport struct {
	ProfileName  string     `json:"profile_name"`
	Target       TargetKind `json:"target"`
	Admitted     bool       `json:"admitted"`
	ProofsCount  int        `json:"proofs_count"`
	ProofsOK     bool       `json:"proofs_ok"`
	Rechecked    bool       `json:"rechecked"`
	TypeNodes    int        `json:"type_nodes"`
	Instances    int        `json:"instances"`
	ExpandedWork uint64     `json:"expanded_work"`
}

// ExplainReport exposes erased dimensions, inferred effects, ownership transfers,
// coverage witnesses, and cost contributors (Chapter 09).
type ExplainReport struct {
	Module            string            `json:"module"`
	SourceDigest      string            `json:"source_digest"`
	InterfaceDigest   string            `json:"interface_digest"`
	Imports           map[string]string `json:"imports,omitempty"`
	Dimensions        map[string]string `json:"dimensions,omitempty"`
	InferredEffects   map[string]string `json:"inferred_effects,omitempty"`
	Ownership         []OwnershipEvent  `json:"ownership,omitempty"`
	CoverageSummaries []CoverageSummary `json:"coverage,omitempty"`
	CostContributors  map[string]string `json:"cost_contributors,omitempty"`
	ProofCount        int               `json:"proof_count"`
}

type OwnershipEvent struct {
	Span   Span   `json:"span"`
	Action string `json:"action"` // bind, move, copy, drop, spend, cleanup
	Origin string `json:"origin"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
}

type CoverageSummary struct {
	Span        Span `json:"span"`
	TotalTuples int  `json:"total_tuples"`
	Covered     int  `json:"covered"`
	Exhaustive  bool `json:"exhaustive"`
}
