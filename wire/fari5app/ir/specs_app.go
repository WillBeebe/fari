package ir

// BackpressurePolicy defines bounded actor mailbox saturation behavior (P3).
type BackpressurePolicy string

const (
	BackpressureReject        BackpressurePolicy = "reject"
	BackpressureDropNewest    BackpressurePolicy = "drop_newest"
	BackpressureBoundedBuffer BackpressurePolicy = "bounded_buffer"
	BackpressureBlockFail     BackpressurePolicy = "block_fail"
)

// SupervisionStrategy defines OTP-style restart scope (P3).
type SupervisionStrategy string

const (
	SuperviseOneForOne  SupervisionStrategy = "one_for_one"
	SuperviseOneForAll  SupervisionStrategy = "one_for_all"
	SuperviseRestForOne SupervisionStrategy = "rest_for_one"
)

// RestartPolicy defines child actor restart behavior.
type RestartPolicy string

const (
	RestartPermanent RestartPolicy = "permanent"
	RestartTransient RestartPolicy = "transient"
	RestartTemporary RestartPolicy = "temporary"
)

// ActorHandler binds one incoming message pattern/variant to a state transition body.
type ActorHandler struct {
	Name        string    `json:"name"`
	MessageName string    `json:"message_name"`
	ParamName   string    `json:"param_name"`
	ParamType   *Type     `json:"param_type"`
	Effects     EffectRow `json:"effects,omitempty"`
	Body        *Expr     `json:"body"`
	Span        Span      `json:"span,omitempty"`
}

// ActorDecl defines a typed bounded actor with per-sender order and mailbox caps (P3).
type ActorDecl struct {
	Name            string             `json:"name"`
	Export          bool               `json:"export,omitempty"`
	StateType       *Type              `json:"state_type"`
	InitExpr        *Expr              `json:"init_expr"`
	MessageType     *Type              `json:"message_type"`
	ReplyType       *Type              `json:"reply_type"`
	MailboxLimit    uint64             `json:"mailbox_limit"`
	Backpressure    BackpressurePolicy `json:"backpressure"`
	PerSenderOrder  bool               `json:"per_sender_order"`
	RestartEpochPin bool               `json:"restart_epoch_pin,omitempty"`
	Effects         EffectRow          `json:"effects,omitempty"`
	Handlers        []ActorHandler     `json:"handlers,omitempty"`
	Budget          BudgetSpec         `json:"budget"`
	Span            Span               `json:"span,omitempty"`
}

// SupervisedChildSpec declares one child managed by a SupervisorSpec.
type SupervisedChildSpec struct {
	Name               string        `json:"name"`
	Actor              string        `json:"actor"`
	Restart            RestartPolicy `json:"restart"`
	BudgetShare        BudgetSpec    `json:"budget_share"`
	ShutdownDeadlineMS uint64        `json:"shutdown_deadline_ms"`
	Span               Span          `json:"span,omitempty"`
}

// SupervisorSpec declares a bounded supervision tree (P3).
type SupervisorSpec struct {
	Name                    string                `json:"name"`
	Export                  bool                  `json:"export,omitempty"`
	Strategy                SupervisionStrategy   `json:"strategy"`
	MaxRestarts             uint64                `json:"max_restarts"`
	WindowMS                uint64                `json:"window_ms"`
	EpochIncrementOnRestart bool                  `json:"epoch_increment_on_restart"`
	OnExhausted             string                `json:"on_exhausted"` // fail, escalate, abstain
	Children                []SupervisedChildSpec `json:"children"`
	Span                    Span                  `json:"span,omitempty"`
}

// --- P4 Service, Workflow, Store, Protocol, CLI, and Client Specs ---

// RouteSpec defines one typed HTTP/RPC route in a ServiceSpec.
type RouteSpec struct {
	Name               string    `json:"name"`
	Method             string    `json:"method"` // GET, POST, PUT, DELETE, RPC
	Path               string    `json:"path"`
	InputType          *Type     `json:"input_type"`
	OutputType         *Type     `json:"output_type"`
	ErrorType          *Type     `json:"error_type"`
	HandlerFn          string    `json:"handler_fn"`
	AuthRequirement    string    `json:"auth_requirement,omitempty"`
	IdempotencyKeyExpr string    `json:"idempotency_key_expr,omitempty"`
	Effects            EffectRow `json:"effects,omitempty"`
	Span               Span      `json:"span,omitempty"`
}

// ServiceSpec defines a typed P4 service profile.
type ServiceSpec struct {
	Name     string      `json:"name"`
	Version  string      `json:"version"`
	Routes   []RouteSpec `json:"routes"`
	Limits   BudgetSpec  `json:"limits"`
	StoreRef string      `json:"store_ref,omitempty"`
	Span     Span        `json:"span,omitempty"`
}

// WorkflowStepSpec declares one durable step in a P4 WorkflowSpec.
type WorkflowStepSpec struct {
	Name        string      `json:"name"`
	Fn          string      `json:"fn"`
	Compensator string      `json:"compensator,omitempty"`
	Retry       RetryPolicy `json:"retry"`
	TimeoutMS   uint64      `json:"timeout_ms,omitempty"`
	Span        Span        `json:"span,omitempty"`
}

// WorkflowSpec defines a durable multi-step P4 workflow.
type WorkflowSpec struct {
	Name              string             `json:"name"`
	InputType         *Type              `json:"input_type"`
	StateType         *Type              `json:"state_type"`
	OutputType        *Type              `json:"output_type"`
	Steps             []WorkflowStepSpec `json:"steps"`
	Checkpoint        CheckpointSchema   `json:"checkpoint"`
	CompensationOrder string             `json:"compensation_order,omitempty"` // reverse_sequential
	Span              Span               `json:"span,omitempty"`
}

// StoreKind classifies durable storage profiles.
type StoreKind string

const (
	StoreKV         StoreKind = "kv"
	StoreRelational StoreKind = "relational"
	StoreEventLog   StoreKind = "event_log"
	StoreDocument   StoreKind = "document"
)

// EntitySpec declares one persisted collection/table in a StoreSpec.
type EntitySpec struct {
	Name              string   `json:"name"`
	KeyType           *Type    `json:"key_type"`
	ValueType         *Type    `json:"value_type"`
	Indexes           []string `json:"indexes,omitempty"`
	UniqueConstraints []string `json:"unique_constraints,omitempty"`
	MaxRecords        uint64   `json:"max_records"`
	Span              Span     `json:"span,omitempty"`
}

// TxPlanSpec describes a bounded optimistic/serializable transaction plan.
type TxPlanSpec struct {
	Name        string   `json:"name"`
	Reads       []string `json:"reads,omitempty"`
	Writes      []string `json:"writes,omitempty"`
	ConflictKey string   `json:"conflict_key,omitempty"`
	MaxOps      uint64   `json:"max_ops"`
	Span        Span     `json:"span,omitempty"`
}

// MigrationSpec declares a versioned store schema evolution plan requiring explicit host approval.
type MigrationSpec struct {
	ID                   string   `json:"id"`
	FromVersion          string   `json:"from_version"`
	ToVersion            string   `json:"to_version"`
	RequiresHostApproval bool     `json:"requires_host_approval"`
	Reversible           bool     `json:"reversible"`
	Steps                []string `json:"steps"`
	Span                 Span     `json:"span,omitempty"`
}

// StoreSpec declares host-backed durable storage schema and transaction contracts (P4).
type StoreSpec struct {
	Name         string          `json:"name"`
	Kind         StoreKind       `json:"kind"`
	Version      string          `json:"version"`
	Entities     []EntitySpec    `json:"entities"`
	Transactions []TxPlanSpec    `json:"transactions,omitempty"`
	Migrations   []MigrationSpec `json:"migrations,omitempty"`
	Span         Span            `json:"span,omitempty"`
}

// ProtocolTransition defines one typed message transition in a P4 session protocol.
type ProtocolTransition struct {
	From        string `json:"from"`
	Sender      string `json:"sender"`
	Receiver    string `json:"receiver"`
	MessageName string `json:"message_name"`
	PayloadType *Type  `json:"payload_type"`
	DeadlineMS  uint64 `json:"deadline_ms,omitempty"`
	To          string `json:"to"`
	Span        Span   `json:"span,omitempty"`
}

// ProtocolSpec defines a multi-party typed protocol (P4).
type ProtocolSpec struct {
	Name         string               `json:"name"`
	Roles        []string             `json:"roles"`
	InitialState string               `json:"initial_state"`
	Terminals    []string             `json:"terminals"`
	Transitions  []ProtocolTransition `json:"transitions"`
	Span         Span                 `json:"span,omitempty"`
}

// CLIArgSpec declares a positional CLI argument.
type CLIArgSpec struct {
	Name     string `json:"name"`
	Type     *Type  `json:"type"`
	Required bool   `json:"required"`
	Help     string `json:"help,omitempty"`
	Span     Span   `json:"span,omitempty"`
}

// CLIFlagSpec declares a CLI flag.
type CLIFlagSpec struct {
	Name    string `json:"name"`
	Short   string `json:"short,omitempty"`
	Type    *Type  `json:"type"`
	Default string `json:"default,omitempty"`
	Help    string `json:"help,omitempty"`
	Span    Span   `json:"span,omitempty"`
}

// CLICommandSpec defines one subcommand of a generated CLI.
type CLICommandSpec struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Args        []CLIArgSpec  `json:"args,omitempty"`
	Flags       []CLIFlagSpec `json:"flags,omitempty"`
	HandlerFn   string        `json:"handler_fn"`
	RouteRef    string        `json:"route_ref,omitempty"`
	Span        Span          `json:"span,omitempty"`
}

// CLISpec declares a CLI profile generated from the application model (P4).
type CLISpec struct {
	Name     string           `json:"name"`
	Summary  string           `json:"summary,omitempty"`
	Commands []CLICommandSpec `json:"commands"`
	Span     Span             `json:"span,omitempty"`
}

// ClientEndpointSpec binds a generated client method to a ServiceSpec route.
type ClientEndpointSpec struct {
	Name       string      `json:"name"`
	RouteRef   string      `json:"route_ref"`
	InputType  *Type       `json:"input_type"`
	OutputType *Type       `json:"output_type"`
	ErrorType  *Type       `json:"error_type"`
	Retry      RetryPolicy `json:"retry"`
	TimeoutMS  uint64      `json:"timeout_ms,omitempty"`
	Span       Span        `json:"span,omitempty"`
}

// ClientSpec declares a typed client SDK profile (P4).
type ClientSpec struct {
	Name          string               `json:"name"`
	TargetService string               `json:"target_service"`
	AuthScheme    string               `json:"auth_scheme,omitempty"`
	Endpoints     []ClientEndpointSpec `json:"endpoints"`
	Span          Span                 `json:"span,omitempty"`
}

// --- P5 Full-Stack Reactive UI, Streams & Extended CSS Specs ---

// VNodeKind enumerates declarative UI node types across web_ui and swift_ui.
type VNodeKind string

const (
	VNodeElement     VNodeKind = "element"
	VNodeText        VNodeKind = "text"
	VNodeBoundText   VNodeKind = "bound_text"
	VNodeIf          VNodeKind = "if"
	VNodeKeyedEach   VNodeKind = "keyed_each"
	VNodeVirtualList VNodeKind = "virtual_list"
	VNodeTable       VNodeKind = "table"
	VNodeDialog      VNodeKind = "dialog"
	VNodeForm        VNodeKind = "form"
	VNodeSVG         VNodeKind = "svg"
	VNodeCanvas      VNodeKind = "canvas"
	VNodeComponent   VNodeKind = "component"
)

// TableColumnSpec defines an accessible column for VNodeTable.
type TableColumnSpec struct {
	Key     string `json:"key"`
	Header  string `json:"header"`
	Scope   string `json:"scope,omitempty"` // col, row
	SortKey string `json:"sort_key,omitempty"`
	Cell    *Expr  `json:"cell,omitempty"`
	Span    Span   `json:"span,omitempty"`
}

// TableSpec defines a structured accessible table node.
type TableSpec struct {
	Caption    string            `json:"caption"`
	RowKeyExpr *Expr             `json:"row_key_expr"`
	RowsExpr   *Expr             `json:"rows_expr"`
	Columns    []TableColumnSpec `json:"columns"`
	MaxRows    uint64            `json:"max_rows"`
	Span       Span              `json:"span,omitempty"`
}

// DialogSpec defines an accessible modal/non-modal dialog node.
type DialogSpec struct {
	Title        string       `json:"title"`
	OpenExpr     *Expr        `json:"open_expr"`
	OnCloseEvent string       `json:"on_close_event"`
	Modal        bool         `json:"modal"`
	FocusTrap    bool         `json:"focus_trap"`
	Children     []*VNodeSpec `json:"children,omitempty"`
	Span         Span         `json:"span,omitempty"`
}

// FormFieldSpec defines a validated form field.
type FormFieldSpec struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	InputType   string `json:"input_type"` // text, number, select, checkbox, textarea
	ValueType   *Type  `json:"value_type"`
	ValidatorFn string `json:"validator_fn,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Span        Span   `json:"span,omitempty"`
}

// FormSpec defines a typed form with client/server validation parity.
type FormSpec struct {
	OnSubmitEvent string          `json:"on_submit_event"`
	Fields        []FormFieldSpec `json:"fields"`
	SubmitLabel   string          `json:"submit_label,omitempty"`
	Span          Span            `json:"span,omitempty"`
}

// VirtualListSpec defines a bounded virtualized list for large datasets (e.g. replay inspector).
type VirtualListSpec struct {
	ItemsExpr     *Expr      `json:"items_expr"`
	KeyExpr       *Expr      `json:"key_expr"`
	ItemVar       string     `json:"item_var"`
	ItemHeightPX  uint32     `json:"item_height_px"`
	ViewportItems uint32     `json:"viewport_items"`
	Overscan      uint32     `json:"overscan"`
	MaxItems      uint64     `json:"max_items"`
	Template      *VNodeSpec `json:"template"`
	Span          Span       `json:"span,omitempty"`
}

// SVGSpec defines a declarative bounded vector graphic scene.
type SVGSpec struct {
	Width       uint32       `json:"width"`
	Height      uint32       `json:"height"`
	ViewBox     string       `json:"view_box"`
	MaxElements uint64       `json:"max_elements"`
	Elements    []*VNodeSpec `json:"elements,omitempty"`
	Span        Span         `json:"span,omitempty"`
}

// CanvasSpec defines a bounded declarative 2D canvas draw scene.
type CanvasSpec struct {
	Width    uint32 `json:"width"`
	Height   uint32 `json:"height"`
	MaxOps   uint64 `json:"max_ops"`
	DrawExpr *Expr  `json:"draw_expr,omitempty"`
	Span     Span   `json:"span,omitempty"`
}

// VNodeSpec is a declarative typed view node for P5 full-stack UI.
type VNodeSpec struct {
	Kind        VNodeKind         `json:"kind"`
	Tag         string            `json:"tag,omitempty"`
	Text        string            `json:"text,omitempty"`
	Expr        *Expr             `json:"expr,omitempty"`
	Cond        *Expr             `json:"cond,omitempty"`
	KeyExpr     *Expr             `json:"key_expr,omitempty"`
	ItemsExpr   *Expr             `json:"items_expr,omitempty"`
	ItemVar     string            `json:"item_var,omitempty"`
	Component   string            `json:"component,omitempty"`
	Attrs       map[string]*Expr  `json:"attrs,omitempty"`
	AriaAttrs   map[string]string `json:"aria_attrs,omitempty"`
	Classes     []string          `json:"classes,omitempty"`
	StyleRefs   []string          `json:"style_refs,omitempty"`
	Events      map[string]string `json:"events,omitempty"`
	Children    []*VNodeSpec      `json:"children,omitempty"`
	Else        []*VNodeSpec      `json:"else,omitempty"`
	VirtualList *VirtualListSpec  `json:"virtual_list,omitempty"`
	Table       *TableSpec        `json:"table,omitempty"`
	Dialog      *DialogSpec       `json:"dialog,omitempty"`
	Form        *FormSpec         `json:"form,omitempty"`
	SVG         *SVGSpec          `json:"svg,omitempty"`
	Canvas      *CanvasSpec       `json:"canvas,omitempty"`
	Span        Span              `json:"span,omitempty"`
}

// DerivedStateSpec declares a memoized pure computation derived from component state.
type DerivedStateSpec struct {
	Name       string `json:"name"`
	ResultType *Type  `json:"result_type"`
	Expr       *Expr  `json:"expr"`
	Span       Span   `json:"span,omitempty"`
}

// UIEventHandler maps a UI intent/stream event to a bounded state update.
type UIEventHandler struct {
	EventName string    `json:"event_name"`
	ParamName string    `json:"param_name,omitempty"`
	ParamType *Type     `json:"param_type,omitempty"`
	Effects   EffectRow `json:"effects,omitempty"`
	Body      *Expr     `json:"body"`
	Span      Span      `json:"span,omitempty"`
}

// UIComponentSpec defines a typed stateful UI component with keyed patching.
type UIComponentSpec struct {
	Name          string             `json:"name"`
	Props         []FieldDecl        `json:"props,omitempty"`
	StateType     *Type              `json:"state_type"`
	InitExpr      *Expr              `json:"init_expr"`
	EventType     *Type              `json:"event_type,omitempty"`
	Derived       []DerivedStateSpec `json:"derived,omitempty"`
	Handlers      []UIEventHandler   `json:"handlers,omitempty"`
	View          *VNodeSpec         `json:"view"`
	KeyedPatching bool               `json:"keyed_patching"`
	Span          Span               `json:"span,omitempty"`
}

// StreamTransport specifies SSE vs WebSocket host event stream.
type StreamTransport string

const (
	StreamSSE StreamTransport = "sse"
	StreamWS  StreamTransport = "websocket"
)

// UIStreamSpec declares a bounded host-supplied stream channel subscription.
type UIStreamSpec struct {
	Name            string          `json:"name"`
	Transport       StreamTransport `json:"transport"`
	Channel         string          `json:"channel"`
	EventType       *Type           `json:"event_type"`
	QueueLimit      uint64          `json:"queue_limit"`
	SequenceOrdered bool            `json:"sequence_ordered"`
	ReconnectMS     uint64          `json:"reconnect_ms,omitempty"`
	Span            Span            `json:"span,omitempty"`
}

// StyleRuleSpec represents one scoped CSS rule with optional media query (e.g. prefers-reduced-motion).
type StyleRuleSpec struct {
	Selector   string            `json:"selector"`
	MediaQuery string            `json:"media_query,omitempty"`
	Properties map[string]string `json:"properties"`
	Span       Span              `json:"span,omitempty"`
}

// StyleSheetSpec defines scoped styles with reduced-motion support.
type StyleSheetSpec struct {
	Name                 string            `json:"name"`
	Scope                string            `json:"scope"`
	ReducedMotionSupport bool              `json:"reduced_motion_support"`
	Tokens               map[string]string `json:"tokens,omitempty"`
	Rules                []StyleRuleSpec   `json:"rules"`
	Span                 Span              `json:"span,omitempty"`
}

// UIRouteSpec binds a URL route to a root UI component.
type UIRouteSpec struct {
	Path      string `json:"path"`
	Component string `json:"component"`
	Title     string `json:"title,omitempty"`
	Span      Span   `json:"span,omitempty"`
}

// UISpec declares a complete P5 UI application surface.
type UISpec struct {
	Name          string            `json:"name"`
	Interactive   bool              `json:"interactive"` // Static SSR requires Interactive=false (script-free)
	RootComponent string            `json:"root_component"`
	Components    []UIComponentSpec `json:"components"`
	Streams       []UIStreamSpec    `json:"streams,omitempty"`
	Styles        []StyleSheetSpec  `json:"styles,omitempty"`
	Routes        []UIRouteSpec     `json:"routes,omitempty"`
	EscapeHTML    bool              `json:"escape_html"`
	KeyboardNav   bool              `json:"keyboard_nav"`
	ReducedMotion bool              `json:"reduced_motion"`
	Span          Span              `json:"span,omitempty"`
}

// --- P7 Executable Scenarios, Generators, Properties & Fault Injection Specs ---

// GeneratorKind classifies bounded shrinkable test input generators.
type GeneratorKind string

const (
	GenIntRange GeneratorKind = "int_range"
	GenBool     GeneratorKind = "bool"
	GenUtf8     GeneratorKind = "utf8"
	GenBytes    GeneratorKind = "bytes"
	GenSeq      GeneratorKind = "seq"
	GenChoice   GeneratorKind = "choice"
	GenRecord   GeneratorKind = "record"
	GenOneOf    GeneratorKind = "one_of"
	GenCustom   GeneratorKind = "custom"
)

// GeneratorSpec declares a bounded, shrinkable P7 test data generator.
type GeneratorSpec struct {
	Name       string        `json:"name"`
	Kind       GeneratorKind `json:"kind"`
	OutputType *Type         `json:"output_type"`
	MinInt     int64         `json:"min_int,omitempty"`
	MaxInt     int64         `json:"max_int,omitempty"`
	MinLen     uint64        `json:"min_len,omitempty"`
	MaxLen     uint64        `json:"max_len,omitempty"`
	ElemGen    string        `json:"elem_gen,omitempty"`
	SubGens    []string      `json:"sub_gens,omitempty"`
	CustomFn   string        `json:"custom_fn,omitempty"`
	Span       Span          `json:"span,omitempty"`
}

// GeneratorBinding binds a named quantifier in a PropertySpec.
type GeneratorBinding struct {
	Name      string `json:"name"`
	Generator string `json:"generator"`
	Type      *Type  `json:"type"`
	Span      Span   `json:"span,omitempty"`
}

// FaultKind classifies deterministic fault injections for P7 scenarios.
type FaultKind string

const (
	FaultDrop           FaultKind = "drop"
	FaultDuplicate      FaultKind = "duplicate"
	FaultReorder        FaultKind = "reorder"
	FaultDelay          FaultKind = "delay"
	FaultCrashRestart   FaultKind = "crash_restart"
	FaultTimeout        FaultKind = "timeout"
	FaultCorruptPayload FaultKind = "corrupt_payload"
	FaultExhaustBudget  FaultKind = "exhaust_budget"
)

// FaultInjectionSpec injects a deterministic fault at a scenario step under virtual clock.
type FaultInjectionSpec struct {
	AtStep       int       `json:"at_step"`
	Kind         FaultKind `json:"kind"`
	TargetTicket string    `json:"target_ticket,omitempty"`
	DelayMS      uint64    `json:"delay_ms,omitempty"`
	Span         Span      `json:"span,omitempty"`
}

// ScenarioEventSpec represents one admitted event in an executable P7 scenario.
type ScenarioEventSpec struct {
	AtMS    uint64 `json:"at_ms"`
	Kind    string `json:"kind"`
	Payload *Expr  `json:"payload"`
	Span    Span   `json:"span,omitempty"`
}

// ScenarioAssertion asserts an expected property or outcome after scenario execution.
type ScenarioAssertion struct {
	Name    string `json:"name"`
	Expr    *Expr  `json:"expr"`
	Message string `json:"message,omitempty"`
	Span    Span   `json:"span,omitempty"`
}

// ScenarioSpec defines an executable deterministic scenario with virtual time & fault injection (P7).
type ScenarioSpec struct {
	Name             string               `json:"name"`
	EntryFn          string               `json:"entry_fn"`
	Seed             uint64               `json:"seed"`
	VirtualClockInit int64                `json:"virtual_clock_init_ms"`
	Events           []ScenarioEventSpec  `json:"events"`
	Faults           []FaultInjectionSpec `json:"faults,omitempty"`
	Assertions       []ScenarioAssertion  `json:"assertions"`
	Differential     bool                 `json:"differential,omitempty"`
	Span             Span                 `json:"span,omitempty"`
}

// PropertySpec defines a shrinkable property check over bounded generators (P7).
type PropertySpec struct {
	Name           string             `json:"name"`
	Quantifiers    []GeneratorBinding `json:"quantifiers"`
	Precondition   *Expr              `json:"precondition,omitempty"`
	Invariant      *Expr              `json:"invariant"`
	MaxCases       int                `json:"max_cases"`
	ShrinkMaxSteps int                `json:"shrink_max_steps"`
	VirtualClock   bool               `json:"virtual_clock,omitempty"`
	Differential   bool               `json:"differential,omitempty"`
	Span           Span               `json:"span,omitempty"`
}
