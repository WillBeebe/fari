package frontend

import "github.com/WillBeebe/fari/wire/fari5app/ir"

// File is the root AST node for one Fari 5 application source file.
type File struct {
	Source       *ir.SourceFile
	Module       string
	HeaderSpan   ir.Span
	Profile      *ProfileDecl
	Imports      []ImportDecl
	Types        []TypeDecl
	Functions    []FuncDecl
	Effects      []EffectDecl
	StateMachine *StateMachineDecl
	Actors       []ActorDecl
	Supervisors  []SupervisorDecl
	Services     []ServiceDecl
	Workflows    []WorkflowDecl
	Stores       []StoreDecl
	Protocols    []ProtocolDecl
	CLIs         []CLIDecl
	Clients      []ClientDecl
	UIs          []UIDecl
	Generators   []GeneratorDecl
	Properties   []PropertyDecl
	Scenarios    []ScenarioDecl
}

// ProfileDecl overrides default profile limits or opt-in Float64 policy.
type ProfileDecl struct {
	Name                           string
	MaxLoopSteps                   *uint64
	MaxAllocBytes                  *uint64
	MaxCallDepth                   *int
	MaxTypeNodes                   *int
	MaxActors                      *int
	MaxPendingTickets              *int
	AllowFloat64                   *bool
	FloatNaN                       ir.NaNPolicy
	FloatInf                       ir.InfPolicy
	FloatRounding                  ir.RoundingMode
	RequireSerializableCheckpoints *bool
	Span                           ir.Span
}

// ImportDecl pins a dependency module digest.
type ImportDecl struct {
	Module          string
	InterfaceDigest string
	SourceDigest    string
	Span            ir.Span
}

// TypeDeclKind distinguishes alias, record, choice, and arena declarations.
type TypeDeclKind string

const (
	DeclAlias  TypeDeclKind = "alias"
	DeclRecord TypeDeclKind = "record"
	DeclChoice TypeDeclKind = "choice"
	DeclArena  TypeDeclKind = "arena"
)

// TypeDecl declares a named type, record, choice ADT, or arena.
type TypeDecl struct {
	Kind      TypeDeclKind
	Name      string
	Export    bool
	Opaque    bool
	Params    []string
	Body      *TypeExpr     // DeclAlias
	Fields    []FieldSpec   // DeclRecord
	Variants  []VariantSpec // DeclChoice
	JSONForm  string        // json "string" on DeclChoice, json "closed" on DeclRecord
	ArenaElem *TypeExpr     // DeclArena
	ArenaMax  uint64        // DeclArena
	Span      ir.Span
}

// FieldSpec is a field declaration in a record, choice variant, or UI prop.
type FieldSpec struct {
	Name          string
	Type          *TypeExpr
	JsonName      string
	OmitIfMissing bool
	Span          ir.Span
}

// VariantSpec is a choice constructor declaration.
type VariantSpec struct {
	Name   string
	Tag    uint32 // 0 means auto-assigned 1-based tag
	Fields []FieldSpec
	Span   ir.Span
}

// TypeExpr represents a syntactic type expression with exact source span.
type TypeExpr struct {
	Name       string      // primitive, built-in constructor, or nominal type
	Args       []*TypeExpr // type arguments
	Nums       []uint64    // numeric bounds/scale/depth parameters in source order
	Labels     []string    // unit, sort order, arena name, effect name, handle kind, rounding/nan/inf
	TupleElems []*TypeExpr // non-nil when Kind is tuple
	IsTuple    bool
	IsClosure  bool
	Once       bool
	Params     []*TypeExpr      // closure params
	Return     *TypeExpr        // closure return
	Effects    []string         // closure effect row
	Use        ir.UseDiscipline // optional explicit linear/affine qualifier
	Span       ir.Span
}

// ParamSpec is a typed function or closure parameter.
type ParamSpec struct {
	Name string
	Type *TypeExpr
	Span ir.Span
}

// FuncDecl declares a pure or effectful function or decision.
type FuncDecl struct {
	Name       string
	Export     bool
	Pure       bool
	IsDecision bool
	Params     []ParamSpec
	Return     *TypeExpr
	Effects    []string
	MaxWork    uint64
	Body       *BlockExpr
	Span       ir.Span
}

// BlockExpr represents a sequence of statements with an optional trailing expression.
type BlockExpr struct {
	Stmts []*Stmt
	Tail  Expr
	Span  ir.Span
}

// StmtKind identifies statement variants.
type StmtKind string

const (
	StmtLet             StmtKind = "let"
	StmtAssign          StmtKind = "assign"
	StmtReturn          StmtKind = "return"
	StmtExpr            StmtKind = "expr"
	StmtIf              StmtKind = "if"
	StmtMatch           StmtKind = "match"
	StmtRepeat          StmtKind = "repeat"
	StmtBreak           StmtKind = "break"
	StmtContinue        StmtKind = "continue"
	StmtDeferCompensate StmtKind = "defer_compensate"
)

// Stmt is one statement inside a BlockExpr.
type Stmt struct {
	Kind        StmtKind
	Name        string
	Mutable     bool
	Type        *TypeExpr
	Value       Expr
	Cond        Expr
	Then        *BlockExpr
	Else        *BlockExpr
	Arms        []MatchArm
	Label       string
	MaxIters    uint64
	Inits       []LetInit
	Body        *BlockExpr
	Args        []Expr
	Compensator string
	Span        ir.Span
}

// LetInit declares one loop state binding in a repeat expression.
type LetInit struct {
	Name    string
	Mutable bool
	Type    *TypeExpr
	Value   Expr
	Span    ir.Span
}

// Expr is implemented by all syntactic expression nodes.
type Expr interface {
	ExprSpan() ir.Span
	exprNode()
}

type exprBase struct{ Span ir.Span }

func (b exprBase) ExprSpan() ir.Span { return b.Span }
func (b exprBase) exprNode()         {}

type (
	UnitLitExpr struct{ exprBase }
	BoolLitExpr struct {
		exprBase
		Value bool
	}
	IntLitExpr struct {
		exprBase
		Raw    string
		Suffix string
	}
	FloatLitExpr struct {
		exprBase
		Raw string
	}
	StringLitExpr struct {
		exprBase
		Value string
	}
	BytesLitExpr struct {
		exprBase
		Value []byte
	}
	IdentExpr struct {
		exprBase
		Name string
	}
	UnaryExpr struct {
		exprBase
		Op      string
		Operand Expr
	}
	BinaryExpr struct {
		exprBase
		Op    string
		Left  Expr
		Right Expr
	}
	CastExpr struct {
		exprBase
		Value Expr
		Type  *TypeExpr
	}
	PropagateExpr struct {
		exprBase
		Value Expr
	}
	FieldExpr struct {
		exprBase
		Target Expr
		Field  string
	}
	TupleIndexExpr struct {
		exprBase
		Target Expr
		Index  int
	}
	TupleLitExpr struct {
		exprBase
		Elems []Expr
	}
	SeqLitExpr struct {
		exprBase
		Elems    []Expr
		Capacity uint64
	}
	RecordLitExpr struct {
		exprBase
		TypeName string
		TypeArgs []*TypeExpr
		Base     Expr // non-nil for record update `Name { ..base, f: v }`
		Fields   []FieldInitExpr
	}
	FieldInitExpr struct {
		Name  string
		Value Expr
		Span  ir.Span
	}
	CallExpr struct {
		exprBase
		Callee    Expr // IdentExpr or FieldExpr (method call or Choice.Variant)
		TypeArgs  []*TypeExpr
		Args      []Expr
		NamedArgs []NamedArgExpr
	}
	NamedArgExpr struct {
		Name  string
		Value Expr
		Span  ir.Span
	}
	IfExpr struct {
		exprBase
		Cond Expr
		Then *BlockExpr
		Else *BlockExpr
	}
	MatchExpr struct {
		exprBase
		Scrutinee Expr
		Arms      []MatchArm
	}
	MatchArm struct {
		Pattern *Pattern
		Guard   Expr
		Body    Expr
		Span    ir.Span
	}
	FoldExpr struct {
		exprBase
		Target   Expr
		Init     Expr
		MaxSteps uint64
		AccVar   string
		ElemVar  string
		IndexVar string
		Step     *BlockExpr
	}
	RepeatExpr struct {
		exprBase
		Label    string
		MaxIters uint64
		Inits    []LetInit
		Body     *BlockExpr
	}
	BreakExpr struct {
		exprBase
		Label string
		Value Expr
	}
	ContinueExpr struct {
		exprBase
		Label string
		Args  []Expr
	}
	ClosureExpr struct {
		exprBase
		Once    bool
		Params  []ParamSpec
		Return  *TypeExpr
		Effects []string
		Body    *BlockExpr
	}
	BlockValueExpr struct {
		exprBase
		Block *BlockExpr
	}
	JsonLitExpr struct {
		exprBase
		Kind   ir.JsonKind
		Value  Expr
		Elems  []Expr
		Fields []FieldInitExpr
	}
	PerformExpr struct {
		exprBase
		Form      string // "await", "perform", "request"
		Effect    string
		Arg       Expr
		TimeoutMS uint64
	}
	CheckpointExpr struct {
		exprBase
		Value Expr
	}
	RestoreExpr struct {
		exprBase
		TargetType *TypeExpr
		Value      Expr
	}
	ReconcileExpr struct {
		exprBase
		Ticket Expr
		OpID   Expr
	}
	SpawnExpr struct {
		exprBase
		Actor  string
		Init   Expr
		Budget *ir.BudgetSpec
	}
	SelectExpr struct {
		exprBase
		Arms []SelectArmExpr
		Else Expr
	}
	SelectArmExpr struct {
		Name    string
		Source  Expr
		BindVar string
		Guard   Expr
		Body    Expr
		Span    ir.Span
	}
	ConcurrentExpr struct {
		exprBase
		Kind     ir.ExprKind // ExprRace, ExprJoin, ExprQuorum
		Quorum   uint64
		Branches []BranchExpr
	}
	BranchExpr struct {
		Name string
		Expr Expr
		Span ir.Span
	}
	DeadlineExpr struct {
		exprBase
		Duration Expr
		Body     *BlockExpr
		Else     *BlockExpr
	}
	RetryExpr struct {
		exprBase
		Policy ir.RetryPolicy
		Body   *BlockExpr
	}
	CompensateExpr struct {
		exprBase
		Compensator string
		CompArg     Expr
		Body        *BlockExpr
	}
	CancelExpr struct {
		exprBase
		Target Expr
	}
)

// Pattern represents a syntactic match pattern.
type Pattern struct {
	Kind      ir.PatternKind
	Name      string
	TypeName  string
	Const     Expr
	Low       Expr
	High      Expr
	Sub       []*Pattern
	Fields    []FieldPat
	JsonState ir.JsonKind
	Span      ir.Span
}

// FieldPat binds one named field in a record or choice variant pattern.
type FieldPat struct {
	Name    string
	Pattern *Pattern
	Span    ir.Span
}

// --- P2-P7 Top-Level Application Declarations ---

type EffectDecl struct {
	Name               string
	Kind               ir.EffectKind
	RequestType        *TypeExpr
	ResultType         *TypeExpr
	RequiredCapability string
	MaxCalls           uint64
	MaxRequestBytes    uint64
	MaxResultBytes     uint64
	DeadlineMS         uint64
	Retry              ir.RetryPolicy
	Delivery           ir.DeliverySemantics
	CompensatingEffect string
	Idempotent         bool
	Span               ir.Span
}

type CheckpointDecl struct {
	StateType           *TypeExpr
	PendingTicketsBound uint64
	EventType           *TypeExpr
	Counters            []FieldSpec
	RequireExactPins    bool
	AllowedMigrations   []string
	Span                ir.Span
}

type ContinuationDecl struct {
	ID            string
	PendingEffect string
	ResumeParam   string
	ResumeType    *TypeExpr
	LiveCaptures  []FieldSpec
	Body          *BlockExpr
	Span          ir.Span
}

type StateMachineDecl struct {
	InitFn        string
	StepFn        string
	InputType     *TypeExpr
	StateType     *TypeExpr
	EventType     *TypeExpr
	ReplyType     *TypeExpr
	Budget        ir.BudgetSpec
	Checkpoint    CheckpointDecl
	Continuations []ContinuationDecl
	Span          ir.Span
}

type ActorHandlerDecl struct {
	Name        string
	MessageName string
	ParamName   string
	ParamType   *TypeExpr
	Effects     []string
	Body        *BlockExpr
	Span        ir.Span
}

type ActorDecl struct {
	Name            string
	Export          bool
	StateType       *TypeExpr
	InitExpr        Expr
	MessageType     *TypeExpr
	ReplyType       *TypeExpr
	MailboxLimit    uint64
	Backpressure    ir.BackpressurePolicy
	PerSenderOrder  bool
	RestartEpochPin bool
	Effects         []string
	Handlers        []ActorHandlerDecl
	Budget          ir.BudgetSpec
	Span            ir.Span
}

type SupervisedChildDecl struct {
	Name               string
	Actor              string
	Restart            ir.RestartPolicy
	BudgetShare        ir.BudgetSpec
	ShutdownDeadlineMS uint64
	Span               ir.Span
}

type SupervisorDecl struct {
	Name                    string
	Export                  bool
	Strategy                ir.SupervisionStrategy
	MaxRestarts             uint64
	WindowMS                uint64
	EpochIncrementOnRestart bool
	OnExhausted             string
	Children                []SupervisedChildDecl
	Span                    ir.Span
}

type RouteDecl struct {
	Name               string
	Method             string
	Path               string
	InputType          *TypeExpr
	OutputType         *TypeExpr
	ErrorType          *TypeExpr
	HandlerFn          string
	AuthRequirement    string
	IdempotencyKeyExpr string
	Effects            []string
	Span               ir.Span
}

type ServiceDecl struct {
	Name     string
	Version  string
	Routes   []RouteDecl
	Limits   ir.BudgetSpec
	StoreRef string
	Span     ir.Span
}

type WorkflowStepDecl struct {
	Name        string
	Fn          string
	Compensator string
	Retry       ir.RetryPolicy
	TimeoutMS   uint64
	Span        ir.Span
}

type WorkflowDecl struct {
	Name              string
	InputType         *TypeExpr
	StateType         *TypeExpr
	OutputType        *TypeExpr
	Steps             []WorkflowStepDecl
	Checkpoint        CheckpointDecl
	CompensationOrder string
	Span              ir.Span
}

type EntityDecl struct {
	Name              string
	KeyType           *TypeExpr
	ValueType         *TypeExpr
	Indexes           []string
	UniqueConstraints []string
	MaxRecords        uint64
	Span              ir.Span
}

type StoreDecl struct {
	Name         string
	Kind         ir.StoreKind
	Version      string
	Entities     []EntityDecl
	Transactions []ir.TxPlanSpec
	Migrations   []ir.MigrationSpec
	Span         ir.Span
}

type ProtocolTransitionDecl struct {
	From        string
	Sender      string
	Receiver    string
	MessageName string
	PayloadType *TypeExpr
	DeadlineMS  uint64
	To          string
	Span        ir.Span
}

type ProtocolDecl struct {
	Name         string
	Roles        []string
	InitialState string
	Terminals    []string
	Transitions  []ProtocolTransitionDecl
	Span         ir.Span
}

type CLIArgDecl struct {
	Name     string
	Type     *TypeExpr
	Required bool
	Help     string
	Span     ir.Span
}

type CLIFlagDecl struct {
	Name    string
	Short   string
	Type    *TypeExpr
	Default string
	Help    string
	Span    ir.Span
}

type CLICommandDecl struct {
	Name        string
	Description string
	Args        []CLIArgDecl
	Flags       []CLIFlagDecl
	HandlerFn   string
	RouteRef    string
	Span        ir.Span
}

type CLIDecl struct {
	Name     string
	Summary  string
	Commands []CLICommandDecl
	Span     ir.Span
}

type ClientEndpointDecl struct {
	Name       string
	RouteRef   string
	InputType  *TypeExpr
	OutputType *TypeExpr
	ErrorType  *TypeExpr
	Retry      ir.RetryPolicy
	TimeoutMS  uint64
	Span       ir.Span
}

type ClientDecl struct {
	Name          string
	TargetService string
	AuthScheme    string
	Endpoints     []ClientEndpointDecl
	Span          ir.Span
}

type VNodeDecl struct {
	Kind        ir.VNodeKind
	Tag         string
	Text        string
	Expr        Expr
	Cond        Expr
	KeyExpr     Expr
	ItemsExpr   Expr
	ItemVar     string
	Component   string
	Attrs       map[string]Expr
	AriaAttrs   map[string]string
	Classes     []string
	StyleRefs   []string
	Events      map[string]string
	Children    []*VNodeDecl
	Else        []*VNodeDecl
	VirtualList *VirtualListDecl
	Table       *TableDecl
	Dialog      *DialogDecl
	Form        *FormDecl
	SVG         *SVGDecl
	Canvas      *CanvasDecl
	Span        ir.Span
}

type TableColumnDecl struct {
	Key     string
	Header  string
	Scope   string
	SortKey string
	Cell    Expr
	Span    ir.Span
}

type TableDecl struct {
	Caption    string
	RowKeyExpr Expr
	RowsExpr   Expr
	Columns    []TableColumnDecl
	MaxRows    uint64
	Span       ir.Span
}

type DialogDecl struct {
	Title        string
	OpenExpr     Expr
	OnCloseEvent string
	Modal        bool
	FocusTrap    bool
	Children     []*VNodeDecl
	Span         ir.Span
}

type FormFieldDecl struct {
	Name        string
	Label       string
	InputType   string
	ValueType   *TypeExpr
	ValidatorFn string
	Required    bool
	Span        ir.Span
}

type FormDecl struct {
	OnSubmitEvent string
	Fields        []FormFieldDecl
	SubmitLabel   string
	Span          ir.Span
}

type VirtualListDecl struct {
	ItemsExpr     Expr
	KeyExpr       Expr
	ItemVar       string
	ItemHeightPX  uint32
	ViewportItems uint32
	Overscan      uint32
	MaxItems      uint64
	Template      *VNodeDecl
	Span          ir.Span
}

type SVGDecl struct {
	Width       uint32
	Height      uint32
	ViewBox     string
	MaxElements uint64
	Elements    []*VNodeDecl
	Span        ir.Span
}

type CanvasDecl struct {
	Width    uint32
	Height   uint32
	MaxOps   uint64
	DrawExpr Expr
	Span     ir.Span
}

type DerivedDecl struct {
	Name       string
	ResultType *TypeExpr
	Expr       Expr
	Span       ir.Span
}

type UIHandlerDecl struct {
	EventName string
	ParamName string
	ParamType *TypeExpr
	Effects   []string
	Body      *BlockExpr
	Span      ir.Span
}

type UIComponentDecl struct {
	Name          string
	Props         []FieldSpec
	StateType     *TypeExpr
	InitExpr      Expr
	EventType     *TypeExpr
	Derived       []DerivedDecl
	Handlers      []UIHandlerDecl
	View          *VNodeDecl
	KeyedPatching bool
	Span          ir.Span
}

type UIStreamDecl struct {
	Name            string
	Transport       ir.StreamTransport
	Channel         string
	EventType       *TypeExpr
	QueueLimit      uint64
	SequenceOrdered bool
	ReconnectMS     uint64
	Span            ir.Span
}

type UIDecl struct {
	Name          string
	Interactive   bool
	RootComponent string
	Components    []UIComponentDecl
	Streams       []UIStreamDecl
	Styles        []ir.StyleSheetSpec
	Routes        []ir.UIRouteSpec
	EscapeHTML    bool
	KeyboardNav   bool
	ReducedMotion bool
	Span          ir.Span
}

type GeneratorDecl struct {
	Name       string
	Kind       ir.GeneratorKind
	OutputType *TypeExpr
	MinInt     int64
	MaxInt     int64
	MinLen     uint64
	MaxLen     uint64
	ElemGen    string
	SubGens    []string
	CustomFn   string
	Span       ir.Span
}

type QuantifierDecl struct {
	Name      string
	Generator string
	Type      *TypeExpr
	Span      ir.Span
}

type PropertyDecl struct {
	Name           string
	Quantifiers    []QuantifierDecl
	Precondition   Expr
	Invariant      Expr
	MaxCases       int
	ShrinkMaxSteps int
	VirtualClock   bool
	Differential   bool
	Span           ir.Span
}

type ScenarioEventDecl struct {
	AtMS    uint64
	Kind    string
	Payload Expr
	Span    ir.Span
}

type ScenarioAssertDecl struct {
	Name    string
	Expr    Expr
	Message string
	Span    ir.Span
}

type ScenarioDecl struct {
	Name             string
	EntryFn          string
	Seed             uint64
	VirtualClockInit int64
	Events           []ScenarioEventDecl
	Faults           []ir.FaultInjectionSpec
	Assertions       []ScenarioAssertDecl
	Differential     bool
	Span             ir.Span
}
