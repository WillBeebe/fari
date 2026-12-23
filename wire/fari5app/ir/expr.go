package ir

// OverflowPolicy controls integer/fixed arithmetic behavior on overflow or divide-by-zero.
type OverflowPolicy string

const (
	OverflowChecked    OverflowPolicy = "checked"
	OverflowSaturating OverflowPolicy = "saturating"
	OverflowExact      OverflowPolicy = "exact"
)

// ConstKind classifies constant literals in ExprConst.
type ConstKind string

const (
	ConstUnit      ConstKind = "unit"
	ConstBool      ConstKind = "bool"
	ConstInt       ConstKind = "int"
	ConstUInt      ConstKind = "uint"
	ConstFixed     ConstKind = "fixed"
	ConstFloat64   ConstKind = "float64"
	ConstTimestamp ConstKind = "timestamp"
	ConstDuration  ConstKind = "duration"
	ConstString    ConstKind = "string"
	ConstBytes     ConstKind = "bytes"
	ConstMillion8  ConstKind = "million8"
)

// UnaryOp identifies unary operations.
type UnaryOp string

const (
	OpNeg        UnaryOp = "neg"
	OpNot        UnaryOp = "not"
	OpBitNot     UnaryOp = "bit_not"
	OpAbs        UnaryOp = "abs"
	OpFloatIsNaN UnaryOp = "float_isnan"
	OpFloatIsInf UnaryOp = "float_isinf"
)

// BinOp identifies binary operations.
type BinOp string

const (
	OpAdd    BinOp = "add"
	OpSub    BinOp = "sub"
	OpMul    BinOp = "mul"
	OpDiv    BinOp = "div"
	OpMod    BinOp = "mod"
	OpEq     BinOp = "eq"
	OpNe     BinOp = "ne"
	OpLt     BinOp = "lt"
	OpLe     BinOp = "le"
	OpGt     BinOp = "gt"
	OpGe     BinOp = "ge"
	OpAnd    BinOp = "and"
	OpOr     BinOp = "or"
	OpBitAnd BinOp = "bit_and"
	OpBitOr  BinOp = "bit_or"
	OpBitXor BinOp = "bit_xor"
	OpShl    BinOp = "shl"
	OpShr    BinOp = "shr"
)

// CollOp identifies deterministic bounded collection operations.
type CollOp string

const (
	// Seq operations.
	CollSeqMap       CollOp = "seq_map"
	CollSeqFilter    CollOp = "seq_filter"
	CollSeqZip       CollOp = "seq_zip"
	CollSeqPartition CollOp = "seq_partition"
	CollSeqSort      CollOp = "seq_sort"
	CollSeqDistinct  CollOp = "seq_distinct"
	CollSeqLen       CollOp = "seq_len"
	CollSeqGet       CollOp = "seq_get"
	CollSeqSlice     CollOp = "seq_slice"
	CollSeqAppend    CollOp = "seq_append"
	CollSeqConcat    CollOp = "seq_concat"
	CollSeqReverse   CollOp = "seq_reverse"

	// Deterministic Map operations.
	CollMapNew     CollOp = "map_new"
	CollMapGet     CollOp = "map_get"
	CollMapPut     CollOp = "map_put"
	CollMapDelete  CollOp = "map_delete"
	CollMapHas     CollOp = "map_has"
	CollMapKeys    CollOp = "map_keys"
	CollMapEntries CollOp = "map_entries"
	CollMapLen     CollOp = "map_len"

	// Deterministic Set operations.
	CollSetNew       CollOp = "set_new"
	CollSetAdd       CollOp = "set_add"
	CollSetRemove    CollOp = "set_remove"
	CollSetHas       CollOp = "set_has"
	CollSetUnion     CollOp = "set_union"
	CollSetIntersect CollOp = "set_intersect"
	CollSetDiff      CollOp = "set_diff"
	CollSetItems     CollOp = "set_items"
	CollSetLen       CollOp = "set_len"

	// Deterministic Queue operations.
	CollQueueNew  CollOp = "queue_new"
	CollQueuePush CollOp = "queue_push"
	CollQueuePop  CollOp = "queue_pop"
	CollQueuePeek CollOp = "queue_peek"
	CollQueueLen  CollOp = "queue_len"

	// Deterministic PQueue operations.
	CollPQueueNew  CollOp = "pqueue_new"
	CollPQueuePush CollOp = "pqueue_push"
	CollPQueuePop  CollOp = "pqueue_pop"
	CollPQueuePeek CollOp = "pqueue_peek"
	CollPQueueLen  CollOp = "pqueue_len"

	// Bounded Arena<Node, Max> operations (P6 recursive ADT substrate).
	CollArenaNew   CollOp = "arena_new"
	CollArenaAlloc CollOp = "arena_alloc"
	CollArenaGet   CollOp = "arena_get"
	CollArenaSet   CollOp = "arena_set"
	CollArenaLen   CollOp = "arena_len"
)

// StringOp identifies explicit Unicode scalar vs byte string operations.
type StringOp string

const (
	StrByteLen     StringOp = "byte_len"
	StrScalarLen   StringOp = "scalar_len"
	StrByteAt      StringOp = "byte_at"
	StrScalarAt    StringOp = "scalar_at"
	StrByteSlice   StringOp = "byte_slice"
	StrScalarSlice StringOp = "scalar_slice"
	StrSplit       StringOp = "split"
	StrJoin        StringOp = "join"
	StrContains    StringOp = "contains"
	StrStartsWith  StringOp = "starts_with"
	StrEndsWith    StringOp = "ends_with"
	StrTrim        StringOp = "trim"
	StrToBytes     StringOp = "to_bytes"
	StrFromBytes   StringOp = "from_bytes"
	StrConcat      StringOp = "concat"
	StrEq          StringOp = "eq"
)

// BytesOp identifies bounded byte slice operations.
type BytesOp string

const (
	BytesLen       BytesOp = "bytes_len"
	BytesAt        BytesOp = "bytes_at"
	BytesSlice     BytesOp = "bytes_slice"
	BytesConcat    BytesOp = "bytes_concat"
	BytesEq        BytesOp = "bytes_eq"
	BytesHexEncode BytesOp = "bytes_hex_encode"
	BytesHexDecode BytesOp = "bytes_hex_decode"
)

// RegexOp identifies bounded DFA-linear regex operations.
type RegexOp string

const (
	RegexMatch   RegexOp = "regex_match"
	RegexFind    RegexOp = "regex_find"
	RegexCapture RegexOp = "regex_capture"
	RegexReplace RegexOp = "regex_replace"
)

// JsonKind classifies JSON value shapes including explicit Missing vs Null distinction.
type JsonKind string

const (
	JsonMissing JsonKind = "missing"
	JsonNull    JsonKind = "null"
	JsonBool    JsonKind = "bool"
	JsonNumber  JsonKind = "number"
	JsonString  JsonKind = "string"
	JsonArray   JsonKind = "array"
	JsonObject  JsonKind = "object"
)

// JsonOp identifies typed JSON codec and field-presence inspection operations.
type JsonOp string

const (
	JsonEncode     JsonOp = "json_encode"
	JsonDecode     JsonOp = "json_decode"
	JsonPresenceOf JsonOp = "json_presence_of"
	JsonGetField   JsonOp = "json_get_field"
)

// TimeOp identifies explicit-unit timestamp and duration math.
type TimeOp string

const (
	TimeAdd          TimeOp = "time_add"
	TimeSub          TimeOp = "time_sub"
	TimeDiff         TimeOp = "time_diff"
	TimeCompare      TimeOp = "time_compare"
	TimeUnixMillis   TimeOp = "time_unix_millis"
	TimeFromUnixMS   TimeOp = "time_from_unix_millis"
	DurationAdd      TimeOp = "duration_add"
	DurationSub      TimeOp = "duration_sub"
	DurationMul      TimeOp = "duration_mul"
	DurationDiv      TimeOp = "duration_div"
	DurationToUnit   TimeOp = "duration_to_unit"
	DurationFromUnit TimeOp = "duration_from_unit"
)

// Million8Op identifies native Million8 value, codec, projection, and schema operations.
type Million8Op string

const (
	M8MillionID  Million8Op = "million_id"
	M8IDValue    Million8Op = "id_value"
	M8Word8      Million8Op = "word8"
	M8Lane       Million8Op = "lane"
	M8LaneAt     Million8Op = "lane_at"
	M8Pack8      Million8Op = "pack8"
	M8Unpack8    Million8Op = "unpack8"
	M8Parse8     Million8Op = "parse8"
	M8Spell8     Million8Op = "spell8"
	M8BandBin    Million8Op = "band_bin"
	M8BinValue   Million8Op = "bin_value"
	M8Feature    Million8Op = "feature"
	M8LevelValue Million8Op = "level_value"
	M8Tile       Million8Op = "tile"
	M8AsRaw      Million8Op = "as_raw"
	M8AsSchema   Million8Op = "as_schema"
)

// PatternKind identifies match patterns.
type PatternKind string

const (
	PatWildcard     PatternKind = "wildcard"
	PatVar          PatternKind = "var"
	PatConst        PatternKind = "const"
	PatRange        PatternKind = "range"
	PatTuple        PatternKind = "tuple"
	PatRecord       PatternKind = "record"
	PatChoice       PatternKind = "choice"
	PatSome         PatternKind = "some"
	PatNone         PatternKind = "none"
	PatOk           PatternKind = "ok"
	PatErr          PatternKind = "err"
	PatJsonPresence PatternKind = "json_presence"
)

// FieldPattern binds a record field in a pattern.
type FieldPattern struct {
	Name    string   `json:"name"`
	Pattern *Pattern `json:"pattern"`
	Span    Span     `json:"span,omitempty"`
}

// Pattern represents a structural pattern in an exhaustive guarded Match.
type Pattern struct {
	Kind      PatternKind    `json:"kind"`
	Name      string         `json:"name,omitempty"`       // var name, choice variant, or json presence kind ("missing"|"null"|"value")
	TypeName  string         `json:"type_name,omitempty"`  // choice/record nominal name
	Const     *Expr          `json:"const,omitempty"`      // literal for PatConst
	Low       *Expr          `json:"low,omitempty"`        // inclusive low for PatRange
	High      *Expr          `json:"high,omitempty"`       // inclusive high for PatRange
	Sub       []*Pattern     `json:"sub,omitempty"`        // tuple elems, choice positional args, or Some/Ok/Err/JsonPresence inner pattern
	Fields    []FieldPattern `json:"fields,omitempty"`     // record/named-variant field patterns
	JsonState JsonKind       `json:"json_state,omitempty"` // JsonMissing, JsonNull, or value
	Span      Span           `json:"span,omitempty"`
}

// MatchArm is one case in an exhaustive guarded Match expression.
type MatchArm struct {
	Pattern *Pattern `json:"pattern"`
	Guard   *Expr    `json:"guard,omitempty"`
	Body    *Expr    `json:"body"`
	Span    Span     `json:"span,omitempty"`
}

// FieldInit initializes one field of a Record or JsonObject literal.
type FieldInit struct {
	Name  string `json:"name"`
	Value *Expr  `json:"value"`
	Span  Span   `json:"span,omitempty"`
}

// LetBinding declares one binding inside Repeat initialization or Let.
type LetBinding struct {
	Name    string `json:"name"`
	Type    *Type  `json:"type,omitempty"`
	Value   *Expr  `json:"value"`
	Mutable bool   `json:"mutable,omitempty"`
	Span    Span   `json:"span,omitempty"`
}

// CaptureBinding declares an immutable value captured by a defunctionalized closure.
type CaptureBinding struct {
	Name  string `json:"name"`
	Type  *Type  `json:"type"`
	Value *Expr  `json:"value"`
	Span  Span   `json:"span,omitempty"`
}

// SelectArm is one branch in a P3 Select expression.
type SelectArm struct {
	Name    string `json:"name"`
	Source  *Expr  `json:"source"`
	BindVar string `json:"bind_var,omitempty"`
	Guard   *Expr  `json:"guard,omitempty"`
	Body    *Expr  `json:"body"`
	Span    Span   `json:"span,omitempty"`
}

// ConcurrentBranch is one branch in a P3 Race, Join, or Quorum expression.
type ConcurrentBranch struct {
	Name string `json:"name"`
	Expr *Expr  `json:"expr"`
	Span Span   `json:"span,omitempty"`
}

// ExprKind enumerates all core, P2 effect/checkpoint, and P3 actor/orchestration IR nodes.
type ExprKind string

const (
	ExprConst          ExprKind = "const"
	ExprVar            ExprKind = "var"
	ExprMove           ExprKind = "move"
	ExprCopy           ExprKind = "copy"
	ExprDrop           ExprKind = "drop"
	ExprLet            ExprKind = "let"
	ExprBlock          ExprKind = "block"
	ExprIf             ExprKind = "if"
	ExprMatch          ExprKind = "match"
	ExprReturn         ExprKind = "return"
	ExprTuple          ExprKind = "tuple"
	ExprTupleIndex     ExprKind = "tuple_index"
	ExprRecord         ExprKind = "record"
	ExprRecordUpdate   ExprKind = "record_update"
	ExprField          ExprKind = "field"
	ExprChoice         ExprKind = "choice"
	ExprOptionSome     ExprKind = "option_some"
	ExprOptionNone     ExprKind = "option_none"
	ExprOptionIsSome   ExprKind = "option_is_some"
	ExprOptionUnwrapOr ExprKind = "option_unwrap_or"
	ExprResultOk       ExprKind = "result_ok"
	ExprResultErr      ExprKind = "result_err"
	ExprPropagate      ExprKind = "propagate" // `?` Result propagation
	ExprJsonLit        ExprKind = "json_lit"
	ExprJsonOp         ExprKind = "json_op"
	ExprUnary          ExprKind = "unary"
	ExprBinary         ExprKind = "binary"
	ExprCast           ExprKind = "cast"
	ExprFold           ExprKind = "fold"
	ExprFoldContinue   ExprKind = "fold_continue"
	ExprFoldBreak      ExprKind = "fold_break"
	ExprRepeat         ExprKind = "repeat"
	ExprBreak          ExprKind = "break"
	ExprContinue       ExprKind = "continue"
	ExprSeqLit         ExprKind = "seq_lit"
	ExprCollectionOp   ExprKind = "collection_op"
	ExprStringOp       ExprKind = "string_op"
	ExprBytesOp        ExprKind = "bytes_op"
	ExprRegexOp        ExprKind = "regex_op"
	ExprTimeOp         ExprKind = "time_op"
	ExprMillion8Op     ExprKind = "million8_op"
	ExprCall           ExprKind = "call"
	ExprMakeClosure    ExprKind = "make_closure"
	ExprCallClosure    ExprKind = "call_closure"

	// P2 Effects, Continuations & Checkpoints.
	ExprPerform    ExprKind = "perform"
	ExprCheckpoint ExprKind = "checkpoint"
	ExprRestore    ExprKind = "restore"
	ExprReconcile  ExprKind = "reconcile"

	// P3 Actors, Supervision & Orchestration.
	ExprSpawn      ExprKind = "spawn"
	ExprSend       ExprKind = "send"
	ExprAsk        ExprKind = "ask"
	ExprSelect     ExprKind = "select"
	ExprRace       ExprKind = "race"
	ExprJoin       ExprKind = "join"
	ExprQuorum     ExprKind = "quorum"
	ExprDeadline   ExprKind = "deadline"
	ExprRetry      ExprKind = "retry"
	ExprCompensate ExprKind = "compensate"
	ExprCancel     ExprKind = "cancel"
)

// Expr is a concrete, JSON-serializable, span-annotated Fari 5 Application IR node.
type Expr struct {
	Kind ExprKind `json:"kind"`
	Type *Type    `json:"type,omitempty"`
	Span Span     `json:"span,omitempty"`

	// Constants.
	ConstKind ConstKind `json:"const_kind,omitempty"`
	BoolVal   bool      `json:"bool_val,omitempty"`
	IntVal    int64     `json:"int_val,omitempty"`
	UintVal   uint64    `json:"uint_val,omitempty"`
	FloatVal  float64   `json:"float_val,omitempty"`
	StrVal    string    `json:"str_val,omitempty"`
	BytesVal  []byte    `json:"bytes_val,omitempty"`
	Scale     uint8     `json:"scale,omitempty"`

	// Names / fields / types / labels.
	Name     string `json:"name,omitempty"`
	TypeName string `json:"type_name,omitempty"`
	Variant  string `json:"variant,omitempty"`
	Field    string `json:"field,omitempty"`
	Label    string `json:"label,omitempty"`
	Index    int    `json:"index,omitempty"`
	Mutable  bool   `json:"mutable,omitempty"`

	// Sub-expressions.
	Target *Expr   `json:"target,omitempty"`
	Cond   *Expr   `json:"cond,omitempty"`
	Then   *Expr   `json:"then,omitempty"`
	Else   *Expr   `json:"else,omitempty"`
	Value  *Expr   `json:"value,omitempty"`
	Left   *Expr   `json:"left,omitempty"`
	Right  *Expr   `json:"right,omitempty"`
	Body   *Expr   `json:"body,omitempty"`
	Init   *Expr   `json:"init,omitempty"`
	Step   *Expr   `json:"step,omitempty"`
	Args   []*Expr `json:"args,omitempty"`

	// Bindings / blocks / structs / matches.
	Stmts    []*Stmt      `json:"stmts,omitempty"`
	Inits    []LetBinding `json:"inits,omitempty"`
	Fields   []FieldInit  `json:"fields,omitempty"`
	Arms     []MatchArm   `json:"arms,omitempty"`
	TypeArgs []*Type      `json:"type_args,omitempty"`

	// Operators & Policies.
	UnaryOp  UnaryOp        `json:"unary_op,omitempty"`
	BinOp    BinOp          `json:"bin_op,omitempty"`
	Overflow OverflowPolicy `json:"overflow,omitempty"`
	Rounding RoundingMode   `json:"rounding,omitempty"`
	Checked  bool           `json:"checked,omitempty"`

	// Loops (Fold / Repeat).
	ElemVar  string `json:"elem_var,omitempty"`
	AccVar   string `json:"acc_var,omitempty"`
	IndexVar string `json:"index_var,omitempty"`
	MaxSteps uint64 `json:"max_steps,omitempty"`
	MaxIters uint64 `json:"max_iters,omitempty"`

	// Collections / Strings / Bytes / Regex / Json / Time.
	CollOp        CollOp    `json:"coll_op,omitempty"`
	StringOp      StringOp  `json:"string_op,omitempty"`
	BytesOp       BytesOp   `json:"bytes_op,omitempty"`
	RegexOp       RegexOp   `json:"regex_op,omitempty"`
	JsonKind      JsonKind  `json:"json_kind,omitempty"`
	JsonOp        JsonOp    `json:"json_op,omitempty"`
	TimeOp        TimeOp    `json:"time_op,omitempty"`
	TimeUnit      TimeUnit  `json:"time_unit,omitempty"`
	SortOrder     SortOrder `json:"sort_order,omitempty"`
	Capacity      uint64    `json:"capacity,omitempty"`
	Pattern       string    `json:"pattern,omitempty"`
	MaxInputBytes uint64    `json:"max_input_bytes,omitempty"`
	Closure       *Expr     `json:"closure,omitempty"`
	KeyFn         *Expr     `json:"key_fn,omitempty"`

	// Defunctionalized closures.
	ClosureTag string           `json:"closure_tag,omitempty"`
	Captures   []CaptureBinding `json:"captures,omitempty"`
	Params     []ParamDecl      `json:"params,omitempty"`
	Once       bool             `json:"once,omitempty"`

	// P2 Effects / Continuations / Checkpoints.
	Effect         string       `json:"effect,omitempty"`
	ContinuationID string       `json:"continuation_id,omitempty"`
	LiveCaptures   []string     `json:"live_captures,omitempty"`
	TimeoutMS      uint64       `json:"timeout_ms,omitempty"`
	IncludePending bool         `json:"include_pending,omitempty"`
	ExpectedPins   *VersionPins `json:"expected_pins,omitempty"`

	// P3 Actors & Orchestration.
	Actor       string             `json:"actor,omitempty"`
	Budget      *BudgetSpec        `json:"budget,omitempty"`
	SelectArms  []SelectArm        `json:"select_arms,omitempty"`
	Branches    []ConcurrentBranch `json:"branches,omitempty"`
	Quorum      uint64             `json:"quorum,omitempty"`
	TieBreak    string             `json:"tie_break,omitempty"`
	LatePolicy  string             `json:"late_policy,omitempty"`
	RetryPolicy *RetryPolicy       `json:"retry_policy,omitempty"`
	Compensator string             `json:"compensator,omitempty"`
	CompArg     *Expr              `json:"comp_arg,omitempty"`
	Reason      string             `json:"reason,omitempty"`
	DeadlineMS  uint64             `json:"deadline_ms,omitempty"`

	// Native Million8 literals and operations (fari.application/2).
	Million8Op     Million8Op `json:"million8_op,omitempty"`
	Million8IDs    []uint32   `json:"million8_ids,omitempty"`
	Million8Schema string     `json:"million8_schema,omitempty"`
	TileX          int        `json:"tile_x,omitempty"`
	TileY          int        `json:"tile_y,omitempty"`
}

// StmtKind classifies statement-level nodes inside ExprBlock or handlers.
type StmtKind string

const (
	StmtLet             StmtKind = "let"
	StmtAssign          StmtKind = "assign"
	StmtExpr            StmtKind = "expr"
	StmtReturn          StmtKind = "return"
	StmtIf              StmtKind = "if"
	StmtMatch           StmtKind = "match"
	StmtRepeat          StmtKind = "repeat"
	StmtBreak           StmtKind = "break"
	StmtContinue        StmtKind = "continue"
	StmtDeferCompensate StmtKind = "defer_compensate"
)

// Stmt is a statement node inside a block or imperative body.
type Stmt struct {
	Kind        StmtKind   `json:"kind"`
	Name        string     `json:"name,omitempty"`
	Type        *Type      `json:"type,omitempty"`
	Value       *Expr      `json:"value,omitempty"`
	Expr        *Expr      `json:"expr,omitempty"`
	Cond        *Expr      `json:"cond,omitempty"`
	Then        []*Stmt    `json:"then,omitempty"`
	Else        []*Stmt    `json:"else,omitempty"`
	Arms        []MatchArm `json:"arms,omitempty"`
	Body        []*Stmt    `json:"body,omitempty"`
	Label       string     `json:"label,omitempty"`
	MaxIters    uint64     `json:"max_iters,omitempty"`
	Mutable     bool       `json:"mutable,omitempty"`
	Compensator string     `json:"compensator,omitempty"`
	Span        Span       `json:"span,omitempty"`
}

const maxWalkDepth = 512

type exprWalker struct {
	fn    func(*Expr) bool
	exprs map[*Expr]bool
	stmts map[*Stmt]bool
	pats  map[*Pattern]bool
}

func newExprWalker(fn func(*Expr) bool) *exprWalker {
	return &exprWalker{
		fn:    fn,
		exprs: make(map[*Expr]bool),
		stmts: make(map[*Stmt]bool),
		pats:  make(map[*Pattern]bool),
	}
}

// WalkExpr traverses e and its nested sub-expressions in pre-order.
// Returning false stops descending into e's children.
func WalkExpr(e *Expr, fn func(*Expr) bool) {
	if e == nil || fn == nil {
		return
	}
	newExprWalker(fn).walkExpr(e, 0)
}

func (w *exprWalker) walkExpr(e *Expr, depth int) {
	if e == nil || depth > maxWalkDepth || w.exprs[e] {
		return
	}
	w.exprs[e] = true
	defer delete(w.exprs, e)
	if !w.fn(e) {
		return
	}
	for _, sub := range []*Expr{e.Target, e.Cond, e.Then, e.Else, e.Value, e.Left, e.Right, e.Body, e.Init, e.Step, e.Closure, e.KeyFn, e.CompArg} {
		w.walkExpr(sub, depth+1)
	}
	for _, a := range e.Args {
		w.walkExpr(a, depth+1)
	}
	for _, init := range e.Inits {
		w.walkExpr(init.Value, depth+1)
	}
	for _, f := range e.Fields {
		w.walkExpr(f.Value, depth+1)
	}
	for _, c := range e.Captures {
		w.walkExpr(c.Value, depth+1)
	}
	for _, arm := range e.Arms {
		w.walkExpr(arm.Guard, depth+1)
		w.walkExpr(arm.Body, depth+1)
		w.walkPattern(arm.Pattern, depth+1)
	}
	for _, sa := range e.SelectArms {
		w.walkExpr(sa.Source, depth+1)
		w.walkExpr(sa.Guard, depth+1)
		w.walkExpr(sa.Body, depth+1)
	}
	for _, br := range e.Branches {
		w.walkExpr(br.Expr, depth+1)
	}
	for _, st := range e.Stmts {
		w.walkStmt(st, depth+1)
	}
}

func (w *exprWalker) walkPattern(p *Pattern, depth int) {
	if p == nil || depth > maxWalkDepth || w.pats[p] {
		return
	}
	w.pats[p] = true
	defer delete(w.pats, p)
	w.walkExpr(p.Const, depth+1)
	w.walkExpr(p.Low, depth+1)
	w.walkExpr(p.High, depth+1)
	for _, s := range p.Sub {
		w.walkPattern(s, depth+1)
	}
	for _, f := range p.Fields {
		w.walkPattern(f.Pattern, depth+1)
	}
}

// WalkStmt traverses st and all enclosed expressions/statements.
func WalkStmt(st *Stmt, fn func(*Expr) bool) {
	if st == nil || fn == nil {
		return
	}
	newExprWalker(fn).walkStmt(st, 0)
}

func (w *exprWalker) walkStmt(st *Stmt, depth int) {
	if st == nil || depth > maxWalkDepth || w.stmts[st] {
		return
	}
	w.stmts[st] = true
	defer delete(w.stmts, st)
	w.walkExpr(st.Value, depth+1)
	w.walkExpr(st.Expr, depth+1)
	w.walkExpr(st.Cond, depth+1)
	for _, s := range st.Then {
		w.walkStmt(s, depth+1)
	}
	for _, s := range st.Else {
		w.walkStmt(s, depth+1)
	}
	for _, s := range st.Body {
		w.walkStmt(s, depth+1)
	}
	for _, arm := range st.Arms {
		w.walkExpr(arm.Guard, depth+1)
		w.walkExpr(arm.Body, depth+1)
		w.walkPattern(arm.Pattern, depth+1)
	}
}

// Ergonomic Expr constructors.
func EBool(v bool, span Span) *Expr {
	return &Expr{Kind: ExprConst, ConstKind: ConstBool, BoolVal: v, Type: TBool(), Span: span}
}
func EInt(v int64, typ *Type, span Span) *Expr {
	return &Expr{Kind: ExprConst, ConstKind: ConstInt, IntVal: v, Type: typ, Span: span}
}
func EUInt(v uint64, typ *Type, span Span) *Expr {
	return &Expr{Kind: ExprConst, ConstKind: ConstUInt, UintVal: v, Type: typ, Span: span}
}
func EStr(v string, max uint64, span Span) *Expr {
	return &Expr{Kind: ExprConst, ConstKind: ConstString, StrVal: v, Type: TUtf8(0, max), Span: span}
}
func EVar(name string, typ *Type, span Span) *Expr {
	return &Expr{Kind: ExprVar, Name: name, Type: typ, Span: span}
}
func EBinary(op BinOp, left, right *Expr, typ *Type, span Span) *Expr {
	return &Expr{Kind: ExprBinary, BinOp: op, Overflow: OverflowChecked, Left: left, Right: right, Type: typ, Span: span}
}
func ECall(fn string, typ *Type, span Span, args ...*Expr) *Expr {
	return &Expr{Kind: ExprCall, Name: fn, Args: args, Type: typ, Span: span}
}
