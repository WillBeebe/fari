package spec

// TokenKind classifies lexer tokens produced by Package A (syntax).
type TokenKind uint16

const (
	TokEOF TokenKind = iota
	TokNewline
	TokIdentLower // lowercase identifier
	TokIdentUpper // uppercase identifier (type, binder, constructor)
	TokInt        // integer literal (raw digits + optional unit suffix in Suffix)
	TokString     // double-quoted printable ASCII literal (raw includes quotes)
	TokGlyph      // <00>..<63> literal in expression position (GlyphVal holds 0..63)
	TokFrameKind  // <say>, <part>, <end>, <cancel>, <which>, <clarify>, <echo>, <refer>, <teach>

	// Punctuation
	TokLParen
	TokRParen
	TokLBrace
	TokRBrace
	TokLBracket
	TokRBracket
	TokLAngle
	TokRAngle
	TokTurbofish // ::<
	TokDot
	TokDotDot // ..
	TokComma
	TokColon
	TokSemi
	TokPipe  // |
	TokArrow // ->
	TokEq    // =
	TokEqEq  // ==
	TokNeq   // !=
	TokLtEq  // <=
	TokGtEq  // >=
	TokPlus
	TokMinus
	TokStar
	TokSlash
	TokPercent
	TokBang
	TokAt
	TokDollar
	TokUnderscore

	// Keywords
	TokFari
	TokImport
	TokExport
	TokType
	TokOpaque
	TokRecord
	TokChoice
	TokProtocol
	TokRoles
	TokTerminal
	TokDeadline
	TokRefrain
	TokDecision
	TokInput
	TokDerives
	TokWhere
	TokDepth
	TokReturns
	TokEnd
	TokExists
	TokFn
	TokOnce
	TokMatch
	TokIf
	TokThen
	TokElse
	TokReturn
	TokBreak
	TokRepeat
	TokEncore
	TokRecourse
	TokAs
	TokUsing
	TokScope
	TokBy
	TokIn
	TokTry
	TokPack
	TokOpen
	TokLet
	TokExpect
	TokServe
	TokGrant
	TokDeny
	TokDefer
	TokEscalate
	TokBecause
	TokPrefer
	TokRest
	TokTrue
	TokFalse
	TokAnd
	TokOr
	TokNot
	TokOf
	TokContains
	TokSet
	TokPhrases
	TokPool
	TokThreads
	TokActor
	TokSpawn
	TokWhen
	TokHost
	TokSend
	TokAwait
	TokAll
	TokAny
	TokCount
	TokTally
	TokQuorum
	TokMajority
	TokUnanimity
	TokVeto
	TokPrevious
	TokRemember
	TokRecalled
	TokFail
	TokMod
	TokWith
	TokMove
)

// Token preserves raw text, leading trivia (whitespace/comments), and exact span
// so FormatLossless reconstructs exact source bytes.
type Token struct {
	Kind     TokenKind
	Raw      string
	Leading  string
	Suffix   string // unit suffix on TokInt (ms, s, m, h, d, k, M, G, KiB, MiB, GiB, %)
	GlyphVal uint16 // 0..63 for TokGlyph
	Span     Span
	InType   bool // true if lexed inside a type slot
}

// File is the root lossless AST node for one `fari 4` source file.
type File struct {
	Source   *SourceFile
	Module   string
	Header   Span
	Tokens   []Token // exact lossless token stream including trailing trivia on TokEOF
	Decls    []Decl
	Stmts    []Stmt // optional top-level stream/script statements
	Trailing string // any trivia before EOF (also mirrored on EOF token)
}

// Decl is a module-level declaration.
type Decl interface {
	declNode()
	DeclSpan() Span
}

type ImportDecl struct {
	Path  string
	Alias string
	Hash  string
	Span  Span
}

func (*ImportDecl) declNode()        {}
func (d *ImportDecl) DeclSpan() Span { return d.Span }

type TypeDecl struct {
	Export  bool
	Opaque  bool
	Name    string
	Params  []BinderAST
	Body    TypeExpr
	Derives []string
	Span    Span
}

func (*TypeDecl) declNode()        {}
func (d *TypeDecl) DeclSpan() Span { return d.Span }

type RecordDecl struct {
	Export  bool
	Name    string
	Params  []BinderAST
	Derives []string
	Fields  []FieldAST
	Span    Span
}

func (*RecordDecl) declNode()        {}
func (d *RecordDecl) DeclSpan() Span { return d.Span }

type ChoiceDecl struct {
	Export   bool
	Name     string
	Params   []BinderAST
	Derives  []string
	Variants []VariantAST
	Span     Span
}

func (*ChoiceDecl) declNode()        {}
func (d *ChoiceDecl) DeclSpan() Span { return d.Span }

type ProtocolDecl struct {
	Export      bool
	Name        string
	Params      []BinderAST
	Roles       []string
	Transitions []ProtocolTransitionAST
	Terminals   []string
	Span        Span
}

func (*ProtocolDecl) declNode()        {}
func (d *ProtocolDecl) DeclSpan() Span { return d.Span }

type ProtocolTransitionAST struct {
	From     string
	Deadline bool
	Sender   string
	Receiver string
	Act      string // say, refer, echo, which, clarify, part, end, cancel, teach
	Payload  TypeExpr
	RefName  string // optional @name correlation
	To       string
	Span     Span
}

type RefrainDecl struct {
	Export     bool
	IsDecision bool
	Name       string
	Params     []BinderAST
	Args       []FieldAST
	Ret        TypeExpr
	Effects    *EffectRowAST
	Where      []PredicateAST
	Depth      *NatAST
	Body       []Stmt
	Span       Span
}

func (*RefrainDecl) declNode()        {}
func (d *RefrainDecl) DeclSpan() Span { return d.Span }

type InputDecl struct {
	Name    string
	Type    TypeExpr
	Default Expr
	Span    Span
}

func (*InputDecl) declNode()        {}
func (d *InputDecl) DeclSpan() Span { return d.Span }

type PoolDecl struct {
	Name    string
	Threads uint64
	Span    Span
}

func (*PoolDecl) declNode()        {}
func (d *PoolDecl) DeclSpan() Span { return d.Span }

type ActorDecl struct {
	Role     string
	Mode     string // serial or threaded
	Threads  uint64
	Pool     string
	Count    uint64
	Handlers []HandlerAST
	Span     Span
}

func (*ActorDecl) declNode()        {}
func (d *ActorDecl) DeclSpan() Span { return d.Span }

type HandlerAST struct {
	Act  string
	Arg  string
	Host bool
	Body []Stmt
	Span Span
}

type PhrasesDecl struct {
	Name  string
	Items []string
	Span  Span
}

func (*PhrasesDecl) declNode()        {}
func (d *PhrasesDecl) DeclSpan() Span { return d.Span }

type BinderAST struct {
	Name string
	Kind KindAST
	Span Span
}

type KindAST struct {
	Name     string // Type, Data, Nat, Dim, Row, Effects, Label, Scope, State
	Protocol string // for State<P>
	Span     Span
}

type FieldAST struct {
	Name    string
	Type    TypeExpr
	FieldID *uint32 // optional explicit Packed1 field ID
	Span    Span
}

type VariantAST struct {
	Name    string
	Tag     *uint32 // optional explicit Packed1 tag
	Payload []PayloadAST
	Returns TypeExpr // optional GADT index refinement
	Span    Span
}

type PayloadAST struct {
	Name string // optional label
	Type TypeExpr
	Span Span
}

type EffectRowAST struct {
	Items []EffectAST
	Tail  string
	Var   string // when written `! E` without braces
	Span  Span
}

type EffectAST struct {
	Kind  string
	Index string
	Span  Span
}

type PredicateAST struct {
	Name  string // Copy, Drop, Data, Eq, Ord, lacks
	Args  []StaticArgAST
	Op    string // <=, <, >=, >, ==, != when arithmetic predicate
	Left  *NatAST
	Right *NatAST
	Span  Span
}

type NatAST struct {
	Op    string // "const", "var", "+", "-", "*", "len"
	Value string // raw digits for const, name for var/len
	Left  *NatAST
	Right *NatAST
	Span  Span
}

type StaticArgAST struct {
	Type    TypeExpr
	Nat     *NatAST
	Effects *EffectRowAST
	Raw     string
	Span    Span
}

// TypeExpr is an unresolved surface type expression.
type TypeExpr interface {
	typeExprNode()
	TypeSpan() Span
}

type NamedTypeExpr struct {
	Module string
	Name   string
	Args   []StaticArgAST
	Span   Span
}

func (*NamedTypeExpr) typeExprNode()    {}
func (t *NamedTypeExpr) TypeSpan() Span { return t.Span }

type TupleTypeExpr struct {
	Elems []TypeExpr
	Span  Span
}

func (*TupleTypeExpr) typeExprNode()    {}
func (t *TupleTypeExpr) TypeSpan() Span { return t.Span }

type RecordTypeExpr struct {
	Fields []FieldAST
	Tail   string
	Span   Span
}

func (*RecordTypeExpr) typeExprNode()    {}
func (t *RecordTypeExpr) TypeSpan() Span { return t.Span }

type FnTypeExpr struct {
	Once    bool
	Params  []TypeExpr
	Ret     TypeExpr
	Effects *EffectRowAST
	Span    Span
}

func (*FnTypeExpr) typeExprNode()    {}
func (t *FnTypeExpr) TypeSpan() Span { return t.Span }

type ExistsTypeExpr struct {
	Binder BinderAST
	Where  []PredicateAST
	Body   TypeExpr
	Span   Span
}

func (*ExistsTypeExpr) typeExprNode()    {}
func (t *ExistsTypeExpr) TypeSpan() Span { return t.Span }

type LabeledTypeExpr struct {
	Inner TypeExpr
	Label LabelAST
	Span  Span
}

func (*LabeledTypeExpr) typeExprNode()    {}
func (t *LabeledTypeExpr) TypeSpan() Span { return t.Span }

type LabelAST struct {
	Readers []string
	Span    Span
}

// Stmt is a statement inside a refrain, decision, handler, or top-level block.
type Stmt interface {
	stmtNode()
	StmtSpan() Span
}

type BindStmt struct {
	Pattern Pattern
	Type    TypeExpr // optional annotation
	Value   Expr
	Span    Span
}

func (*BindStmt) stmtNode()        {}
func (s *BindStmt) StmtSpan() Span { return s.Span }

type ReturnStmt struct {
	Value Expr
	Span  Span
}

func (*ReturnStmt) stmtNode()        {}
func (s *ReturnStmt) StmtSpan() Span { return s.Span }

type BreakStmt struct {
	Label string
	Span  Span
}

func (*BreakStmt) stmtNode()        {}
func (s *BreakStmt) StmtSpan() Span { return s.Span }

type ExprStmt struct {
	Expr Expr
	Span Span
}

func (*ExprStmt) stmtNode()        {}
func (s *ExprStmt) StmtSpan() Span { return s.Span }

type IfStmt struct {
	Cond Expr
	Then []Stmt
	Else []Stmt
	Span Span
}

func (*IfStmt) stmtNode()        {}
func (s *IfStmt) StmtSpan() Span { return s.Span }

type RepeatStmt struct {
	Label string
	Count *NatAST
	Body  []Stmt
	Span  Span
}

func (*RepeatStmt) stmtNode()        {}
func (s *RepeatStmt) StmtSpan() Span { return s.Span }

type EncoreStmt struct {
	Retries uint64
	Body    []Stmt
	ErrVar  string
	Handler []Stmt
	Span    Span
}

func (*EncoreStmt) stmtNode()        {}
func (s *EncoreStmt) StmtSpan() Span { return s.Span }

type RecourseHandlerStmt struct {
	Body    []Stmt
	ErrVar  string
	Codes   []string
	Handler []Stmt
	Span    Span
}

func (*RecourseHandlerStmt) stmtNode()        {}
func (s *RecourseHandlerStmt) StmtSpan() Span { return s.Span }

type RecourseNoteStmt struct {
	Value Expr
	Span  Span
}

func (*RecourseNoteStmt) stmtNode()        {}
func (s *RecourseNoteStmt) StmtSpan() Span { return s.Span }

type UsingStmt struct {
	Name  string
	Value Expr
	Body  []Stmt
	Span  Span
}

func (*UsingStmt) stmtNode()        {}
func (s *UsingStmt) StmtSpan() Span { return s.Span }

type ScopeStmt struct {
	ScopeVar string
	Issuer   Expr
	Body     []Stmt
	Span     Span
}

func (*ScopeStmt) stmtNode()        {}
func (s *ScopeStmt) StmtSpan() Span { return s.Span }

type OpenStmt struct {
	Target  Expr
	Static  string
	Binding string
	Body    []Stmt
	Span    Span
}

func (*OpenStmt) stmtNode()        {}
func (s *OpenStmt) StmtSpan() Span { return s.Span }

type ExpectStmt struct {
	Cond Expr
	Code string
	Span Span
}

func (*ExpectStmt) stmtNode()        {}
func (s *ExpectStmt) StmtSpan() Span { return s.Span }

type ServeStmt struct {
	Route string
	Value Expr
	Span  Span
}

func (*ServeStmt) stmtNode()        {}
func (s *ServeStmt) StmtSpan() Span { return s.Span }

type RulingStmt struct {
	Kind    string // grant, deny, defer, escalate
	Payload Expr
	Reason  Expr
	Span    Span
}

func (*RulingStmt) stmtNode()        {}
func (s *RulingStmt) StmtSpan() Span { return s.Span }

type RestStmt struct{ Span Span }

func (*RestStmt) stmtNode()        {}
func (s *RestStmt) StmtSpan() Span { return s.Span }

type FailStmt struct {
	Code    string
	Message Expr
	Span    Span
}

func (*FailStmt) stmtNode()        {}
func (s *FailStmt) StmtSpan() Span { return s.Span }

type FrameStmt struct {
	Target   string // optional receipt binding name
	Sender   string
	Kind     string // say, part, end, cancel, which, clarify, echo, refer, teach
	Glyphs   []uint16
	Payload  Expr   // optional $var or string or expr
	Ref      string // optional @var
	RefScope string // optional circuit qualifier
	Span     Span
}

func (*FrameStmt) stmtNode()        {}
func (s *FrameStmt) StmtSpan() Span { return s.Span }

// Expr is a surface expression.
type Expr interface {
	exprNode()
	ExprSpan() Span
}

type IdentExpr struct {
	Name   string
	Prefix byte // 0, '$', '@'
	Span   Span
}

func (*IdentExpr) exprNode()        {}
func (e *IdentExpr) ExprSpan() Span { return e.Span }

type QualIdentExpr struct {
	Qualifier string
	Name      string
	Span      Span
}

func (*QualIdentExpr) exprNode()        {}
func (e *QualIdentExpr) ExprSpan() Span { return e.Span }

type IntLitExpr struct {
	Raw    string
	Suffix string
	Span   Span
}

func (*IntLitExpr) exprNode()        {}
func (e *IntLitExpr) ExprSpan() Span { return e.Span }

type BoolLitExpr struct {
	Value bool
	Span  Span
}

func (*BoolLitExpr) exprNode()        {}
func (e *BoolLitExpr) ExprSpan() Span { return e.Span }

type StringLitExpr struct {
	Value string
	Span  Span
}

func (*StringLitExpr) exprNode()        {}
func (e *StringLitExpr) ExprSpan() Span { return e.Span }

type GlyphWordExpr struct {
	Glyphs []uint16
	Span   Span
}

func (*GlyphWordExpr) exprNode()        {}
func (e *GlyphWordExpr) ExprSpan() Span { return e.Span }

type UnitLitExpr struct{ Span Span }

func (*UnitLitExpr) exprNode()        {}
func (e *UnitLitExpr) ExprSpan() Span { return e.Span }

type TupleExpr struct {
	Elems []Expr
	Span  Span
}

func (*TupleExpr) exprNode()        {}
func (e *TupleExpr) ExprSpan() Span { return e.Span }

type ListExpr struct {
	Elems []Expr
	Span  Span
}

func (*ListExpr) exprNode()        {}
func (e *ListExpr) ExprSpan() Span { return e.Span }

type RecordExpr struct {
	TypeName string // empty for anonymous structural record
	Fields   []RecordFieldInit
	Spread   Expr // optional ..base
	Span     Span
}

type RecordFieldInit struct {
	Name  string
	Value Expr
	Span  Span
}

func (*RecordExpr) exprNode()        {}
func (e *RecordExpr) ExprSpan() Span { return e.Span }

type FieldAccessExpr struct {
	Target Expr
	Field  string
	Span   Span
}

func (*FieldAccessExpr) exprNode()        {}
func (e *FieldAccessExpr) ExprSpan() Span { return e.Span }

type CallExpr struct {
	Callee    Expr
	TypeArgs  []StaticArgAST // from ::<...>
	Args      []Expr
	NamedArgs []RecordFieldInit // optional named args
	Span      Span
}

func (*CallExpr) exprNode()        {}
func (e *CallExpr) ExprSpan() Span { return e.Span }

type UnaryExpr struct {
	Op   string // not, -, try, move
	Expr Expr
	Span Span
}

func (*UnaryExpr) exprNode()        {}
func (e *UnaryExpr) ExprSpan() Span { return e.Span }

type BinaryExpr struct {
	Op    string // +, -, *, /, mod, ==, !=, <, <=, >, >=, and, or, percent_of, prefer, contains
	Left  Expr
	Right Expr
	Span  Span
}

func (*BinaryExpr) exprNode()        {}
func (e *BinaryExpr) ExprSpan() Span { return e.Span }

type IfExpr struct {
	Cond Expr
	Then Expr
	Else Expr
	Span Span
}

func (*IfExpr) exprNode()        {}
func (e *IfExpr) ExprSpan() Span { return e.Span }

type MatchExpr struct {
	Scrutinees []Expr // 1 or more pipe-separated scrutinees
	Arms       []MatchArm
	Span       Span
}

type MatchArm struct {
	Patterns []Pattern // one per scrutinee
	Guard    Expr      // optional `if cond`
	Body     Expr
	Stmts    []Stmt // optional statement arm (e.g. rest or ruling)
	Span     Span
}

func (*MatchExpr) exprNode()        {}
func (e *MatchExpr) ExprSpan() Span { return e.Span }

type ClosureExpr struct {
	Once    bool
	Params  []FieldAST
	Ret     TypeExpr
	Effects *EffectRowAST
	Body    Expr
	Stmts   []Stmt
	Span    Span
}

func (*ClosureExpr) exprNode()        {}
func (e *ClosureExpr) ExprSpan() Span { return e.Span }

type PackExpr struct {
	Witness StaticArgAST
	Value   Expr
	Span    Span
}

func (*PackExpr) exprNode()        {}
func (e *PackExpr) ExprSpan() Span { return e.Span }

type OpenExpr struct {
	Target  Expr
	Static  string
	Binding string
	Body    Expr
	Span    Span
}

func (*OpenExpr) exprNode()        {}
func (e *OpenExpr) ExprSpan() Span { return e.Span }

type FrameExpr struct {
	Sender  string
	Kind    string
	Glyphs  []uint16
	Payload Expr
	Ref     string
	Span    Span
}

func (*FrameExpr) exprNode()        {}
func (e *FrameExpr) ExprSpan() Span { return e.Span }

type AscribeExpr struct {
	Expr Expr
	Type TypeExpr
	Span Span
}

func (*AscribeExpr) exprNode()        {}
func (e *AscribeExpr) ExprSpan() Span { return e.Span }

type PreviousExpr struct {
	Sender string
	Span   Span
}

func (*PreviousExpr) exprNode()        {}
func (e *PreviousExpr) ExprSpan() Span { return e.Span }

type SendActorExpr struct {
	Target  Expr
	Act     string
	Payload Expr
	IsPool  bool
	Span    Span
}

func (*SendActorExpr) exprNode()        {}
func (e *SendActorExpr) ExprSpan() Span { return e.Span }

type AwaitExpr struct {
	Kind    string // await, all, any
	Target  Expr
	Timeout Expr
	Span    Span
}

func (*AwaitExpr) exprNode()        {}
func (e *AwaitExpr) ExprSpan() Span { return e.Span }

type TallyExpr struct {
	Op     string // tally, count, quorum, majority, unanimity, veto
	Target Expr
	Word   Expr
	Quorum Expr
	Span   Span
}

func (*TallyExpr) exprNode()        {}
func (e *TallyExpr) ExprSpan() Span { return e.Span }

// Pattern is a match or binding pattern.
type Pattern interface {
	patNode()
	PatSpan() Span
}

type WildPat struct{ Span Span }

func (*WildPat) patNode()        {}
func (p *WildPat) PatSpan() Span { return p.Span }

type VarPat struct {
	Name string
	Span Span
}

func (*VarPat) patNode()        {}
func (p *VarPat) PatSpan() Span { return p.Span }

type LitPat struct {
	Expr Expr
	Span Span
}

func (*LitPat) patNode()        {}
func (p *LitPat) PatSpan() Span { return p.Span }

type RangePat struct {
	Low  Expr
	High Expr
	Span Span
}

func (*RangePat) patNode()        {}
func (p *RangePat) PatSpan() Span { return p.Span }

type CtorPat struct {
	Qualifier string
	Name      string
	Args      []Pattern
	Span      Span
}

func (*CtorPat) patNode()        {}
func (p *CtorPat) PatSpan() Span { return p.Span }

type TuplePat struct {
	Elems []Pattern
	Span  Span
}

func (*TuplePat) patNode()        {}
func (p *TuplePat) PatSpan() Span { return p.Span }

type ContainsPat struct {
	SetName string
	Span    Span
}

func (*ContainsPat) patNode()        {}
func (p *ContainsPat) PatSpan() Span { return p.Span }
