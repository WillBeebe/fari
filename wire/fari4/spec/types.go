package spec

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
)

// NominalID uniquely identifies a nominal type declaration (opaque, record, choice, protocol).
type NominalID struct {
	Module  string `json:"module"`
	Name    string `json:"name"`
	Lineage uint64 `json:"lineage,omitempty"`
}

func (n NominalID) String() string {
	if n.Module == "" || n.Module == "main" {
		return n.Name
	}
	return n.Module + "." + n.Name
}

// Binder is a static parameter binder `Name: Kind`.
type Binder struct {
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	Span Span   `json:"span,omitempty"`
}

// Predicate is a static constraint in a `where` clause.
type Predicate struct {
	Kind       PredicateKind `json:"kind,omitempty"` // Copy, Drop, Data, Eq, Ord, Lacks
	TypeArg    Type          `json:"-"`
	RowVar     string        `json:"row_var,omitempty"`
	Field      string        `json:"field,omitempty"`
	Constraint *Constraint   `json:"-"` // arithmetic constraint when Kind == ""
	Span       Span          `json:"span,omitempty"`
}

// StaticVal is a resolved static argument matching one of the 9 kinds.
type StaticVal struct {
	Kind    Kind
	Type    Type
	Nat     NatExpr
	Dim     Dim
	Row     *TRecord
	Effects EffectRow
	Label   Label
	Scope   ScopeID
	State   string
}

// Equal reports equality of two resolved static values.
func (s StaticVal) Equal(o StaticVal) bool {
	if !s.Kind.Equal(o.Kind) {
		return false
	}
	switch s.Kind.Tag {
	case KindType, KindData:
		return EqualType(s.Type, o.Type)
	case KindNat:
		return s.Nat.Equal(o.Nat)
	case KindDim:
		return s.Dim.Equal(o.Dim)
	case KindRow:
		return EqualType(s.Row, o.Row)
	case KindEffects:
		return s.Effects.Equal(o.Effects)
	case KindLabel:
		return s.Label.Equal(o.Label)
	case KindScope:
		return s.Scope == o.Scope
	case KindState:
		return s.State == o.State
	default:
		return false
	}
}

func (s StaticVal) String() string {
	switch s.Kind.Tag {
	case KindType, KindData:
		if s.Type == nil {
			return "<nil>"
		}
		return s.Type.String()
	case KindNat:
		return s.Nat.String()
	case KindDim:
		return s.Dim.String()
	case KindRow:
		if s.Row == nil {
			return "{}"
		}
		return s.Row.String()
	case KindEffects:
		return s.Effects.String()
	case KindLabel:
		return s.Label.String()
	case KindScope:
		return string(s.Scope)
	case KindState:
		return s.State
	default:
		return "?"
	}
}

// Type is the normalized static type representation shared by all packages.
type Type interface {
	typeNode()
	String() string
	Discipline() UseDiscipline
}

// TVar is a rigid type variable.
type TVar struct {
	Name       string
	Kind       Kind
	Use        UseDiscipline // defaults to UseLinear for unconstrained T: Type
	Predicates map[PredicateKind]bool
	Skolem     bool
}

func (*TVar) typeNode() {}
func (t *TVar) String() string {
	return t.Name
}
func (t *TVar) Discipline() UseDiscipline {
	if t.Kind.Tag == KindData || t.Predicates[PredData] || t.Predicates[PredCopy] {
		return UseReusable
	}
	if t.Predicates[PredDrop] {
		return UseAffine
	}
	if t.Use == UseReusable && t.Kind.Tag == KindType && len(t.Predicates) == 0 {
		// Unconstrained T: Type defaults to linear (must be used once).
		return UseLinear
	}
	return t.Use
}

// TMeta is a unification unknown used only during bidirectional elaboration.
// The kernel Recheck rejects any remaining TMeta with F4-INFER.
type TMeta struct {
	ID       int
	Kind     Kind
	Solution Type
}

func (*TMeta) typeNode() {}
func (t *TMeta) String() string {
	if t.Solution != nil {
		return t.Solution.String()
	}
	return fmt.Sprintf("?%d", t.ID)
}
func (t *TMeta) Discipline() UseDiscipline {
	if t.Solution != nil {
		return t.Solution.Discipline()
	}
	return UseReusable
}

// PrimKind identifies built-in primitive types.
type PrimKind uint8

const (
	PrimUnit PrimKind = iota
	PrimNever
	PrimBool
	PrimToken
	PrimGlyph // Alphabet = 16 or 64
)

// TPrim represents Unit, Never, Bool, Token, or Glyph<A>.
type TPrim struct {
	Kind     PrimKind
	Alphabet int // 16 or 64 for PrimGlyph
}

func (*TPrim) typeNode() {}
func (t *TPrim) String() string {
	switch t.Kind {
	case PrimUnit:
		return "Unit"
	case PrimNever:
		return "Never"
	case PrimBool:
		return "Bool"
	case PrimToken:
		return "Token"
	case PrimGlyph:
		return fmt.Sprintf("Glyph<%d>", t.Alphabet)
	default:
		return "Prim?"
	}
}
func (*TPrim) Discipline() UseDiscipline { return UseReusable }

// TQuantity is Quantity<U, L, H> with inclusive bounds in 0..2^64-1.
type TQuantity struct {
	Dim  Dim
	Low  NatExpr
	High NatExpr
}

// NewUInt returns Range<0, 2^64-1>.
func NewUInt() *TQuantity {
	return &TQuantity{Dim: DimOne(), Low: NatConst(0), High: NatConst(math.MaxUint64)}
}

// NewRange returns Quantity<One, lo, hi>.
func NewRange(lo, hi NatExpr) *TQuantity {
	return &TQuantity{Dim: DimOne(), Low: lo, High: hi}
}

func (*TQuantity) typeNode() {}
func (t *TQuantity) String() string {
	if t.Dim.IsOne() {
		lo, lok := t.Low.IsConst()
		hi, hok := t.High.IsConst()
		if lok && hok && lo.Sign() == 0 && hi.Cmp(new(big.Int).SetUint64(math.MaxUint64)) == 0 {
			return "UInt"
		}
		return fmt.Sprintf("Range<%s,%s>", t.Low, t.High)
	}
	if t.Dim.IsPercent() {
		lo, lok := t.Low.IsConst()
		hi, hok := t.High.IsConst()
		if lok && hok && lo.Sign() == 0 && hi.Cmp(big.NewInt(100)) == 0 {
			return "Share"
		}
		return fmt.Sprintf("Percent<%s,%s>", t.Low, t.High)
	}
	return fmt.Sprintf("Quantity<%s,%s,%s>", t.Dim, t.Low, t.High)
}
func (*TQuantity) Discipline() UseDiscipline { return UseReusable }

// TFin is Fin<N>, indices 0..N-1. Fin<0> is uninhabited.
type TFin struct{ N NatExpr }

func (*TFin) typeNode()                 {}
func (t *TFin) String() string          { return fmt.Sprintf("Fin<%s>", t.N) }
func (*TFin) Discipline() UseDiscipline { return UseReusable }

// TSeq is Seq<Elem, Low, High>. Vec<T,N> = Seq<T,N,N>, Window<T,N> = Seq<T,0,N>.
type TSeq struct {
	Elem Type
	Low  NatExpr
	High NatExpr
}

func (*TSeq) typeNode() {}
func (t *TSeq) String() string {
	if t.Low.Equal(t.High) {
		return fmt.Sprintf("Vec<%s,%s>", t.Elem, t.Low)
	}
	if lo, ok := t.Low.IsConst(); ok && lo.Sign() == 0 {
		return fmt.Sprintf("Window<%s,%s>", t.Elem, t.High)
	}
	return fmt.Sprintf("Seq<%s,%s,%s>", t.Elem, t.Low, t.High)
}
func (*TSeq) Discipline() UseDiscipline { return UseReusable }

// BytesKind distinguishes Bytes, printable Ascii, and validated Utf8.
type BytesKind uint8

const (
	BytesRaw BytesKind = iota
	BytesAscii
	BytesUtf8
)

// TBytes is Bytes<L,H>, Ascii<L,H>, or Utf8<L,H>.
type TBytes struct {
	Kind BytesKind
	Low  NatExpr
	High NatExpr
}

func (*TBytes) typeNode() {}
func (t *TBytes) String() string {
	name := "Bytes"
	if t.Kind == BytesAscii {
		name = "Ascii"
	} else if t.Kind == BytesUtf8 {
		name = "Utf8"
	}
	return fmt.Sprintf("%s<%s,%s>", name, t.Low, t.High)
}
func (*TBytes) Discipline() UseDiscipline { return UseReusable }

// TTuple is an immutable tuple (arity >= 2; arity 0 is Unit).
type TTuple struct{ Elems []Type }

func (*TTuple) typeNode() {}
func (t *TTuple) String() string {
	ps := make([]string, len(t.Elems))
	for i, e := range t.Elems {
		ps[i] = e.String()
	}
	return "(" + strings.Join(ps, ", ") + ")"
}
func (t *TTuple) Discipline() UseDiscipline {
	u := UseReusable
	for _, e := range t.Elems {
		u = u.Combine(e.Discipline())
	}
	return u
}

// RowField is one named field in a structural record or row.
type RowField struct {
	Name string
	Type Type
}

// TRecord is a structural record {f: T, ..Tail} sorted by Name.
type TRecord struct {
	Fields []RowField
	Tail   string // empty when closed
	TailID int    // >0 for flexible inference row var
}

func (*TRecord) typeNode() {}
func (t *TRecord) String() string {
	ps := make([]string, 0, len(t.Fields)+1)
	for _, f := range t.Fields {
		ps = append(ps, fmt.Sprintf("%s: %s", f.Name, f.Type))
	}
	if t.Tail != "" {
		ps = append(ps, ".."+t.Tail)
	} else if t.TailID > 0 {
		ps = append(ps, fmt.Sprintf("..?r%d", t.TailID))
	}
	return "{" + strings.Join(ps, ", ") + "}"
}
func (*TRecord) Discipline() UseDiscipline { return UseReusable } // Rows range over Data fields (Ch 01)

// TOption is Option<Elem>.
type TOption struct{ Elem Type }

func (*TOption) typeNode()                   {}
func (t *TOption) String() string            { return fmt.Sprintf("Option<%s>", t.Elem) }
func (t *TOption) Discipline() UseDiscipline { return t.Elem.Discipline() }

// TResult is Result<Ok, Err>.
type TResult struct {
	Ok  Type
	Err Type
}

func (*TResult) typeNode()                   {}
func (t *TResult) String() string            { return fmt.Sprintf("Result<%s,%s>", t.Ok, t.Err) }
func (t *TResult) Discipline() UseDiscipline { return t.Ok.Discipline().Combine(t.Err.Discipline()) }

// TNominal is an applied nominal type (opaque, record, choice, or protocol).
type TNominal struct {
	ID      NominalID
	Opaque  bool
	Args    []StaticVal
	Derives map[PredicateKind]bool
	Use     UseDiscipline
}

func (*TNominal) typeNode() {}
func (t *TNominal) String() string {
	if len(t.Args) == 0 {
		return t.ID.String()
	}
	ps := make([]string, len(t.Args))
	for i, a := range t.Args {
		ps[i] = a.String()
	}
	return fmt.Sprintf("%s<%s>", t.ID, strings.Join(ps, ","))
}
func (t *TNominal) Discipline() UseDiscipline {
	if t.ID.Module == CustodyIssuerModule {
		if cs, ok := LookupCustodyType(t.ID.Name); ok {
			return cs.Use
		}
		return UseLinear // fail closed on unknown custody issuer nominal
	}
	if t.Use != UseReusable {
		return t.Use
	}
	return UseReusable
}

// ControlSummary describes a closure's latent label requirements and invocation sink.
type ControlSummary struct {
	CaptureLabel   Label // meet of captured values' labels
	RequiredSink   Label // widest audience of any latent sink inside body (NoReaders if none)
	HasLatentSink  bool
	InActorHandler bool
	ReadsPrevious  bool
	SendsMessage   bool
}

// TFn is Fn(Params) -> Ret ! Effects or Once(Params) -> Ret ! Effects.
type TFn struct {
	Once    bool
	Params  []Type
	Ret     Type
	Effects EffectRow
	Control ControlSummary
	CostVar string
}

func (*TFn) typeNode() {}
func (t *TFn) String() string {
	kw := "Fn"
	if t.Once {
		kw = "Once"
	}
	ps := make([]string, len(t.Params))
	for i, p := range t.Params {
		ps[i] = p.String()
	}
	return fmt.Sprintf("%s(%s) -> %s ! %s", kw, strings.Join(ps, ", "), t.Ret, t.Effects)
}
func (t *TFn) Discipline() UseDiscipline {
	if t.Once {
		return UseLinear
	}
	return UseReusable
}

// TExists is exists Binder where Where . Body.
type TExists struct {
	Binder Binder
	Where  []Predicate
	Body   Type
}

func (*TExists) typeNode() {}
func (t *TExists) String() string {
	return fmt.Sprintf("exists %s: %s . %s", t.Binder.Name, t.Binder.Kind, t.Body)
}
func (t *TExists) Discipline() UseDiscipline { return t.Body.Discipline() }

// TLabeled is T @ Label.
type TLabeled struct {
	Inner Type
	Label Label
}

func (*TLabeled) typeNode()                   {}
func (t *TLabeled) String() string            { return fmt.Sprintf("%s @ %s", t.Inner, t.Label) }
func (t *TLabeled) Discipline() UseDiscipline { return t.Inner.Discipline() }

// TIndex is Index<K, V, N>.
type TIndex struct {
	Key   Type
	Value Type
	Cap   NatExpr
}

func (*TIndex) typeNode()                 {}
func (t *TIndex) String() string          { return fmt.Sprintf("Index<%s,%s,%s>", t.Key, t.Value, t.Cap) }
func (*TIndex) Discipline() UseDiscipline { return UseReusable }

// TSet is Set<K, N>.
type TSet struct {
	Key Type
	Cap NatExpr
}

func (*TSet) typeNode()                 {}
func (t *TSet) String() string          { return fmt.Sprintf("Set<%s,%s>", t.Key, t.Cap) }
func (*TSet) Discipline() UseDiscipline { return UseReusable }

// TTree is Tree<T, D, N>.
type TTree struct {
	Elem  Type
	Depth NatExpr
	Nodes NatExpr
}

func (*TTree) typeNode()                 {}
func (t *TTree) String() string          { return fmt.Sprintf("Tree<%s,%s,%s>", t.Elem, t.Depth, t.Nodes) }
func (*TTree) Discipline() UseDiscipline { return UseReusable }

// TInstant is Instant<Clock>.
type TInstant struct{ Clock ScopeID }

func (*TInstant) typeNode()                 {}
func (t *TInstant) String() string          { return fmt.Sprintf("Instant<%s>", t.Clock) }
func (*TInstant) Discipline() UseDiscipline { return UseReusable }

// TRef is Ref<C, I, Sender, Kind, L, H> — scoped, reusable receipt reference (NOT Data).
type TRef struct {
	Circuit ScopeID
	FrameID string
	Sender  string
	Kind    string
	Low     NatExpr
	High    NatExpr
}

func (*TRef) typeNode() {}
func (t *TRef) String() string {
	return fmt.Sprintf("Ref<%s,%s,%s,%s,%s,%s>", t.Circuit, t.FrameID, t.Sender, t.Kind, t.Low, t.High)
}
func (*TRef) Discipline() UseDiscipline { return UseReusable }

// TAnswer is Answer<C, I, Peer> — affine right to clarify once.
type TAnswer struct {
	Circuit ScopeID
	FrameID string
	Peer    string
}

func (*TAnswer) typeNode() {}
func (t *TAnswer) String() string {
	return fmt.Sprintf("Answer<%s,%s,%s>", t.Circuit, t.FrameID, t.Peer)
}
func (*TAnswer) Discipline() UseDiscipline { return UseAffine }

// TTail is Tail<C, S, I, N> — linear open streaming tail.
type TTail struct {
	Circuit ScopeID
	Sender  string
	FrameID string
	AccLen  NatExpr
}

func (*TTail) typeNode() {}
func (t *TTail) String() string {
	return fmt.Sprintf("Tail<%s,%s,%s,%s>", t.Circuit, t.Sender, t.FrameID, t.AccLen)
}
func (*TTail) Discipline() UseDiscipline { return UseLinear }

// TEndpoint is Endpoint<C, Protocol, Role, State> — linear session endpoint.
type TEndpoint struct {
	Circuit  ScopeID
	Protocol string
	Role     string
	State    string
}

func (*TEndpoint) typeNode() {}
func (t *TEndpoint) String() string {
	return fmt.Sprintf("Endpoint<%s,%s,%s>", t.Circuit, t.Protocol, t.State)
}
func (*TEndpoint) Discipline() UseDiscipline { return UseLinear }

// TActor is Actor<M, Role, Mode>.
type TActor struct {
	Mesh ScopeID
	Role string
	Mode string // "serial" or "threaded"
}

func (*TActor) typeNode()                 {}
func (t *TActor) String() string          { return fmt.Sprintf("Actor<%s,%s,%s>", t.Mesh, t.Role, t.Mode) }
func (*TActor) Discipline() UseDiscipline { return UseReusable }

// TTicket is Ticket<M, I, From, To, A> — linear pending actor request.
type TTicket struct {
	Mesh    ScopeID
	ID      string
	From    string
	To      string
	Payload Type
}

func (*TTicket) typeNode() {}
func (t *TTicket) String() string {
	return fmt.Sprintf("Ticket<%s,%s,%s,%s,%s>", t.Mesh, t.ID, t.From, t.To, t.Payload)
}
func (*TTicket) Discipline() UseDiscipline { return UseLinear }

// TRound is Round<M, I, From, Pool, N, A> — linear pool broadcast round.
type TRound struct {
	Mesh    ScopeID
	ID      string
	From    string
	Pool    string
	N       NatExpr
	Payload Type
}

func (*TRound) typeNode() {}
func (t *TRound) String() string {
	return fmt.Sprintf("Round<%s,%s,%s,%s,%s,%s>", t.Mesh, t.ID, t.From, t.Pool, t.N, t.Payload)
}
func (*TRound) Discipline() UseDiscipline { return UseLinear }

// TReply is Reply<M, I, From, To, A> — scoped verified actor reply.
type TReply struct {
	Mesh    ScopeID
	ID      string
	From    string
	To      string
	Payload Type
}

func (*TReply) typeNode() {}
func (t *TReply) String() string {
	return fmt.Sprintf("Reply<%s,%s,%s,%s,%s>", t.Mesh, t.ID, t.From, t.To, t.Payload)
}
func (*TReply) Discipline() UseDiscipline { return UseReusable }

// TTally is Tally<I, N> — opaque settled counts indexed by round I.
type TTally struct {
	RoundID ScopeID
	N       NatExpr
}

func (*TTally) typeNode()                 {}
func (t *TTally) String() string          { return fmt.Sprintf("Tally<%s,%s>", t.RoundID, t.N) }
func (*TTally) Discipline() UseDiscipline { return UseReusable }

// TPermit is a scoped authority permit (WritePermit, CommitPermit, SendPermit, ReleasePermit).
type TPermit struct {
	Kind     string
	Scope    ScopeID
	Reusable bool
	Audience Label
}

func (*TPermit) typeNode() {}
func (t *TPermit) String() string {
	return fmt.Sprintf("%s<%s>", t.Kind, t.Scope)
}
func (t *TPermit) Discipline() UseDiscipline {
	if t.Reusable {
		return UseReusable
	}
	return UseAffine
}

// TWriter is Writer<S> — linear recording writer.
type TWriter struct{ Scope ScopeID }

func (*TWriter) typeNode()                 {}
func (t *TWriter) String() string          { return fmt.Sprintf("Writer<%s>", t.Scope) }
func (*TWriter) Discipline() UseDiscipline { return UseLinear }

// TOwner is Owner<S> — scoped live owner binding (reusable within scope).
type TOwner struct{ Scope ScopeID }

func (*TOwner) typeNode()                 {}
func (t *TOwner) String() string          { return fmt.Sprintf("Owner<%s>", t.Scope) }
func (*TOwner) Discipline() UseDiscipline { return UseReusable }

// TStart is Start<S> — one-use operator gesture to open a recording writer.
type TStart struct{ Scope ScopeID }

func (*TStart) typeNode()                 {}
func (t *TStart) String() string          { return fmt.Sprintf("Start<%s>", t.Scope) }
func (*TStart) Discipline() UseDiscipline { return UseAffine }

// TProposal is Proposal<S> — affine pending memory proposal.
type TProposal struct{ Scope ScopeID }

func (*TProposal) typeNode()                 {}
func (t *TProposal) String() string          { return fmt.Sprintf("Proposal<%s>", t.Scope) }
func (*TProposal) Discipline() UseDiscipline { return UseAffine }

// THead is Head<S> — committed memory head reference.
type THead struct{ Scope ScopeID }

func (*THead) typeNode()                 {}
func (t *THead) String() string          { return fmt.Sprintf("Head<%s>", t.Scope) }
func (*THead) Discipline() UseDiscipline { return UseReusable }

// TCredential is an opaque credential that is never Data, Eq, printable, or serializable.
type TCredential struct{ Scope ScopeID }

func (*TCredential) typeNode()                 {}
func (t *TCredential) String() string          { return fmt.Sprintf("Credential<%s>", t.Scope) }
func (*TCredential) Discipline() UseDiscipline { return UseAffine }

// TReservation is a linear opaque nonlinear-admission reservation (e.g. hedge tickets).
type TReservation struct {
	PlanID ScopeID
	Cap    uint64
}

func (*TReservation) typeNode()                 {}
func (t *TReservation) String() string          { return fmt.Sprintf("Reservation<%s,%d>", t.PlanID, t.Cap) }
func (*TReservation) Discipline() UseDiscipline { return UseLinear }

// TSnapshot, TPatch, TEvent separate reactive clock domains (Chapter 07).
type TSnapshot struct {
	Scope ScopeID
	Rev   string
	Elem  Type
}

func (*TSnapshot) typeNode()                 {}
func (t *TSnapshot) String() string          { return fmt.Sprintf("Snapshot<%s,%s,%s>", t.Scope, t.Rev, t.Elem) }
func (*TSnapshot) Discipline() UseDiscipline { return UseReusable }

type TPatch struct {
	Scope ScopeID
	From  string
	To    string
	Elem  Type
}

func (*TPatch) typeNode() {}
func (t *TPatch) String() string {
	return fmt.Sprintf("Patch<%s,%s,%s,%s>", t.Scope, t.From, t.To, t.Elem)
}
func (*TPatch) Discipline() UseDiscipline { return UseReusable }

type TEvent struct {
	Scope ScopeID
	ID    string
	Elem  Type
}

func (*TEvent) typeNode()                 {}
func (t *TEvent) String() string          { return fmt.Sprintf("Event<%s,%s,%s>", t.Scope, t.ID, t.Elem) }
func (*TEvent) Discipline() UseDiscipline { return UseReusable }

// TAudio covers SourceScore, Performance, PayloadScore, Mix, and PCM<Rate,Channels,Frames>.
type TAudio struct {
	Kind     string // SourceScore, Performance, PayloadScore, Mix, PCM
	Rate     NatExpr
	Channels NatExpr
	Frames   NatExpr
}

func (*TAudio) typeNode() {}
func (t *TAudio) String() string {
	if t.Kind == "PCM" {
		return fmt.Sprintf("PCM<%s,%s,%s>", t.Rate, t.Channels, t.Frames)
	}
	return t.Kind
}
func (*TAudio) Discipline() UseDiscipline { return UseReusable }

// TCodec and TPreserved model typed codec descriptors and preserving spellings.
type TCodec struct {
	Elem     Type
	Alphabet Type
	Low      NatExpr
	High     NatExpr
	DescID   string
}

func (*TCodec) typeNode() {}
func (t *TCodec) String() string {
	return fmt.Sprintf("Codec<%s,%s,%s,%s>", t.Elem, t.Alphabet, t.Low, t.High)
}
func (*TCodec) Discipline() UseDiscipline { return UseReusable }

type TPreserved struct {
	Elem   Type
	DescID string
}

func (*TPreserved) typeNode()                 {}
func (t *TPreserved) String() string          { return fmt.Sprintf("Preserved<%s,%s>", t.Elem, t.DescID) }
func (*TPreserved) Discipline() UseDiscipline { return UseReusable }

// TDecodedEvent is an offline-decoded recorded event (never accepted as a live receipt).
type TDecodedEvent struct{ Kind string }

func (*TDecodedEvent) typeNode()                 {}
func (t *TDecodedEvent) String() string          { return fmt.Sprintf("DecodedEvent<%s>", t.Kind) }
func (*TDecodedEvent) Discipline() UseDiscipline { return UseReusable }

// TSimulatedReceipt is a synthetic player receipt (never accepted as a live receipt).
type TSimulatedReceipt struct{ Kind string }

func (*TSimulatedReceipt) typeNode()                 {}
func (t *TSimulatedReceipt) String() string          { return fmt.Sprintf("SimulatedReceipt<%s>", t.Kind) }
func (*TSimulatedReceipt) Discipline() UseDiscipline { return UseReusable }

// UnwrapLabel splits a TLabeled into its inner type and label (Public if unlabeled).
func UnwrapLabel(t Type) (Type, Label) {
	if l, ok := t.(*TLabeled); ok {
		inner, lbl := UnwrapLabel(l.Inner)
		return inner, l.Label.Meet(lbl)
	}
	return t, PublicLabel()
}

// WrapLabel attaches lbl if it is not Public.
func WrapLabel(t Type, lbl Label) Type {
	if lbl.Kind == LabelPublic {
		return t
	}
	inner, existing := UnwrapLabel(t)
	return &TLabeled{Inner: inner, Label: existing.Meet(lbl)}
}

// Deref resolves solved TMeta chains.
func Deref(t Type) Type {
	for {
		m, ok := t.(*TMeta)
		if !ok || m.Solution == nil {
			return t
		}
		t = m.Solution
	}
}

// EqualPredicate checks definitional structural equality of two static predicates.
func EqualPredicate(a, b Predicate) bool {
	return equalPredicateAlpha(a, b, nil, nil, 0)
}

func alphaSameName(aName, bName string, envA, envB map[string]int) bool {
	da, ba := envA[aName]
	db, bb := envB[bName]
	if ba || bb {
		return ba && bb && da == db
	}
	return aName == bName
}

func copyAlphaEnv(env map[string]int) map[string]int {
	out := make(map[string]int, len(env)+1)
	for k, v := range env {
		out[k] = v
	}
	return out
}

func equalNatAlpha(a, b NatExpr, envA, envB map[string]int) bool {
	if len(envA) == 0 && len(envB) == 0 {
		return a.Equal(b)
	}
	if a.constVal().Cmp(b.constVal()) != 0 || len(a.Terms) != len(b.Terms) {
		return false
	}
	used := make([]bool, len(b.Terms))
	for _, ta := range a.Terms {
		matched := false
		for j, tb := range b.Terms {
			if used[j] || ta.Coeff.Cmp(tb.Coeff) != 0 {
				continue
			}
			if alphaSameName(ta.Var, tb.Var, envA, envB) {
				used[j] = true
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func equalDimAlpha(a, b Dim, envA, envB map[string]int) bool {
	if len(envA) == 0 && len(envB) == 0 {
		return a.Equal(b)
	}
	if a.Var != "" || b.Var != "" {
		return len(a.Entries) == 0 && len(b.Entries) == 0 && alphaSameName(a.Var, b.Var, envA, envB)
	}
	if len(a.Entries) != len(b.Entries) {
		return false
	}
	used := make([]bool, len(b.Entries))
	for _, ea := range a.Entries {
		matched := false
		for j, eb := range b.Entries {
			if used[j] || ea.Exp != eb.Exp {
				continue
			}
			aName, bName := ea.Base, eb.Base
			if strings.HasPrefix(aName, "$") && strings.HasPrefix(bName, "$") {
				if alphaSameName(aName[1:], bName[1:], envA, envB) {
					used[j] = true
					matched = true
					break
				}
			} else if aName == bName {
				used[j] = true
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func equalLabelAlpha(a, b Label, envA, envB map[string]int) bool {
	if len(envA) == 0 && len(envB) == 0 {
		return a.Equal(b)
	}
	if a.Kind == LabelVar && b.Kind == LabelVar {
		return alphaSameName(a.Var, b.Var, envA, envB)
	}
	return a.Equal(b)
}

func equalEffectsAlpha(a, b EffectRow, envA, envB map[string]int) bool {
	if len(envA) == 0 && len(envB) == 0 {
		return a.Equal(b)
	}
	if !alphaSameName(a.Tail, b.Tail, envA, envB) || len(a.Items) != len(b.Items) {
		return false
	}
	used := make([]bool, len(b.Items))
	for _, ea := range a.Items {
		matched := false
		for j, eb := range b.Items {
			if used[j] || ea.Kind != eb.Kind {
				continue
			}
			if alphaSameName(ea.Index, eb.Index, envA, envB) {
				used[j] = true
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func equalStaticValAlpha(a, b StaticVal, envA, envB map[string]int, depth int) bool {
	if !a.Kind.Equal(b.Kind) {
		return false
	}
	switch a.Kind.Tag {
	case KindType, KindData:
		return equalTypeAlpha(a.Type, b.Type, envA, envB, depth)
	case KindNat:
		return equalNatAlpha(a.Nat, b.Nat, envA, envB)
	case KindDim:
		return equalDimAlpha(a.Dim, b.Dim, envA, envB)
	case KindRow:
		return equalTypeAlpha(a.Row, b.Row, envA, envB, depth)
	case KindEffects:
		return equalEffectsAlpha(a.Effects, b.Effects, envA, envB)
	case KindLabel:
		return equalLabelAlpha(a.Label, b.Label, envA, envB)
	case KindScope:
		return alphaSameName(string(a.Scope), string(b.Scope), envA, envB)
	case KindState:
		return alphaSameName(a.State, b.State, envA, envB)
	default:
		return false
	}
}

func equalConstraintAlpha(a, b Constraint, envA, envB map[string]int) bool {
	if a.Tag != b.Tag || a.Mod != b.Mod || a.Rem != b.Rem || len(a.Children) != len(b.Children) {
		return false
	}
	if !equalNatAlpha(a.Left, b.Left, envA, envB) || !equalNatAlpha(a.Right, b.Right, envA, envB) {
		return false
	}
	for i := range a.Children {
		if !equalConstraintAlpha(a.Children[i], b.Children[i], envA, envB) {
			return false
		}
	}
	return true
}

func equalPredicateAlpha(a, b Predicate, envA, envB map[string]int, depth int) bool {
	if a.Kind != b.Kind || a.Field != b.Field || !alphaSameName(a.RowVar, b.RowVar, envA, envB) {
		return false
	}
	if (a.TypeArg == nil) != (b.TypeArg == nil) {
		return false
	}
	if a.TypeArg != nil && !equalTypeAlpha(a.TypeArg, b.TypeArg, envA, envB, depth) {
		return false
	}
	if (a.Constraint == nil) != (b.Constraint == nil) {
		return false
	}
	if a.Constraint != nil && !equalConstraintAlpha(*a.Constraint, *b.Constraint, envA, envB) {
		return false
	}
	return true
}

// EqualType checks definitional structural equality (following solved TMeta).
func EqualType(a, b Type) bool {
	return equalTypeAlpha(a, b, nil, nil, 0)
}

func equalTypeAlpha(a, b Type, envA, envB map[string]int, depth int) bool {
	a, b = Deref(a), Deref(b)
	if a == nil || b == nil {
		return a == b
	}
	switch x := a.(type) {
	case *TVar:
		y, ok := b.(*TVar)
		return ok && alphaSameName(x.Name, y.Name, envA, envB) && x.Kind.Equal(y.Kind)
	case *TMeta:
		y, ok := b.(*TMeta)
		return ok && x.ID == y.ID
	case *TPrim:
		y, ok := b.(*TPrim)
		return ok && x.Kind == y.Kind && x.Alphabet == y.Alphabet
	case *TQuantity:
		y, ok := b.(*TQuantity)
		return ok && equalDimAlpha(x.Dim, y.Dim, envA, envB) && equalNatAlpha(x.Low, y.Low, envA, envB) && equalNatAlpha(x.High, y.High, envA, envB)
	case *TFin:
		y, ok := b.(*TFin)
		return ok && equalNatAlpha(x.N, y.N, envA, envB)
	case *TSeq:
		y, ok := b.(*TSeq)
		return ok && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth) && equalNatAlpha(x.Low, y.Low, envA, envB) && equalNatAlpha(x.High, y.High, envA, envB)
	case *TBytes:
		y, ok := b.(*TBytes)
		return ok && x.Kind == y.Kind && equalNatAlpha(x.Low, y.Low, envA, envB) && equalNatAlpha(x.High, y.High, envA, envB)
	case *TTuple:
		y, ok := b.(*TTuple)
		if !ok || len(x.Elems) != len(y.Elems) {
			return false
		}
		for i := range x.Elems {
			if !equalTypeAlpha(x.Elems[i], y.Elems[i], envA, envB, depth) {
				return false
			}
		}
		return true
	case *TRecord:
		y, ok := b.(*TRecord)
		if !ok || !alphaSameName(x.Tail, y.Tail, envA, envB) || x.TailID != y.TailID || len(x.Fields) != len(y.Fields) {
			return false
		}
		for i := range x.Fields {
			if x.Fields[i].Name != y.Fields[i].Name || !equalTypeAlpha(x.Fields[i].Type, y.Fields[i].Type, envA, envB, depth) {
				return false
			}
		}
		return true
	case *TOption:
		y, ok := b.(*TOption)
		return ok && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth)
	case *TResult:
		y, ok := b.(*TResult)
		return ok && equalTypeAlpha(x.Ok, y.Ok, envA, envB, depth) && equalTypeAlpha(x.Err, y.Err, envA, envB, depth)
	case *TNominal:
		y, ok := b.(*TNominal)
		if !ok || x.ID != y.ID || x.Opaque != y.Opaque || len(x.Args) != len(y.Args) {
			return false
		}
		for i := range x.Args {
			if !equalStaticValAlpha(x.Args[i], y.Args[i], envA, envB, depth) {
				return false
			}
		}
		return true
	case *TFn:
		y, ok := b.(*TFn)
		if !ok || x.Once != y.Once || !equalEffectsAlpha(x.Effects, y.Effects, envA, envB) || !equalTypeAlpha(x.Ret, y.Ret, envA, envB, depth) || len(x.Params) != len(y.Params) {
			return false
		}
		for i := range x.Params {
			if !equalTypeAlpha(x.Params[i], y.Params[i], envA, envB, depth) {
				return false
			}
		}
		return true
	case *TExists:
		y, ok := b.(*TExists)
		if !ok || !x.Binder.Kind.Equal(y.Binder.Kind) || len(x.Where) != len(y.Where) {
			return false
		}
		subA := copyAlphaEnv(envA)
		subB := copyAlphaEnv(envB)
		nextDepth := depth + 1
		subA[x.Binder.Name] = nextDepth
		subB[y.Binder.Name] = nextDepth
		for i := range x.Where {
			if !equalPredicateAlpha(x.Where[i], y.Where[i], subA, subB, nextDepth) {
				return false
			}
		}
		return equalTypeAlpha(x.Body, y.Body, subA, subB, nextDepth)
	case *TLabeled:
		y, ok := b.(*TLabeled)
		return ok && equalLabelAlpha(x.Label, y.Label, envA, envB) && equalTypeAlpha(x.Inner, y.Inner, envA, envB, depth)
	case *TIndex:
		y, ok := b.(*TIndex)
		return ok && equalTypeAlpha(x.Key, y.Key, envA, envB, depth) && equalTypeAlpha(x.Value, y.Value, envA, envB, depth) && equalNatAlpha(x.Cap, y.Cap, envA, envB)
	case *TSet:
		y, ok := b.(*TSet)
		return ok && equalTypeAlpha(x.Key, y.Key, envA, envB, depth) && equalNatAlpha(x.Cap, y.Cap, envA, envB)
	case *TTree:
		y, ok := b.(*TTree)
		return ok && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth) && equalNatAlpha(x.Depth, y.Depth, envA, envB) && equalNatAlpha(x.Nodes, y.Nodes, envA, envB)
	case *TInstant:
		y, ok := b.(*TInstant)
		return ok && alphaSameName(string(x.Clock), string(y.Clock), envA, envB)
	case *TRef:
		y, ok := b.(*TRef)
		return ok && alphaSameName(string(x.Circuit), string(y.Circuit), envA, envB) && x.FrameID == y.FrameID && x.Sender == y.Sender && x.Kind == y.Kind && equalNatAlpha(x.Low, y.Low, envA, envB) && equalNatAlpha(x.High, y.High, envA, envB)
	case *TAnswer:
		y, ok := b.(*TAnswer)
		return ok && alphaSameName(string(x.Circuit), string(y.Circuit), envA, envB) && x.FrameID == y.FrameID && x.Peer == y.Peer
	case *TTail:
		y, ok := b.(*TTail)
		return ok && alphaSameName(string(x.Circuit), string(y.Circuit), envA, envB) && x.Sender == y.Sender && x.FrameID == y.FrameID && equalNatAlpha(x.AccLen, y.AccLen, envA, envB)
	case *TEndpoint:
		y, ok := b.(*TEndpoint)
		return ok && alphaSameName(string(x.Circuit), string(y.Circuit), envA, envB) && x.Protocol == y.Protocol && x.Role == y.Role && alphaSameName(x.State, y.State, envA, envB)
	case *TActor:
		y, ok := b.(*TActor)
		return ok && alphaSameName(string(x.Mesh), string(y.Mesh), envA, envB) && x.Role == y.Role && x.Mode == y.Mode
	case *TTicket:
		y, ok := b.(*TTicket)
		return ok && alphaSameName(string(x.Mesh), string(y.Mesh), envA, envB) && x.ID == y.ID && x.From == y.From && x.To == y.To && equalTypeAlpha(x.Payload, y.Payload, envA, envB, depth)
	case *TRound:
		y, ok := b.(*TRound)
		return ok && alphaSameName(string(x.Mesh), string(y.Mesh), envA, envB) && x.ID == y.ID && x.From == y.From && x.Pool == y.Pool && equalNatAlpha(x.N, y.N, envA, envB) && equalTypeAlpha(x.Payload, y.Payload, envA, envB, depth)
	case *TReply:
		y, ok := b.(*TReply)
		return ok && alphaSameName(string(x.Mesh), string(y.Mesh), envA, envB) && x.ID == y.ID && x.From == y.From && x.To == y.To && equalTypeAlpha(x.Payload, y.Payload, envA, envB, depth)
	case *TTally:
		y, ok := b.(*TTally)
		return ok && alphaSameName(string(x.RoundID), string(y.RoundID), envA, envB) && equalNatAlpha(x.N, y.N, envA, envB)
	case *TPermit:
		y, ok := b.(*TPermit)
		return ok && x.Kind == y.Kind && alphaSameName(string(x.Scope), string(y.Scope), envA, envB) && x.Reusable == y.Reusable && equalLabelAlpha(x.Audience, y.Audience, envA, envB)
	case *TWriter:
		y, ok := b.(*TWriter)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB)
	case *TOwner:
		y, ok := b.(*TOwner)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB)
	case *TStart:
		y, ok := b.(*TStart)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB)
	case *TProposal:
		y, ok := b.(*TProposal)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB)
	case *THead:
		y, ok := b.(*THead)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB)
	case *TCredential:
		y, ok := b.(*TCredential)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB)
	case *TReservation:
		y, ok := b.(*TReservation)
		return ok && alphaSameName(string(x.PlanID), string(y.PlanID), envA, envB) && x.Cap == y.Cap
	case *TSnapshot:
		y, ok := b.(*TSnapshot)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB) && x.Rev == y.Rev && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth)
	case *TPatch:
		y, ok := b.(*TPatch)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB) && x.From == y.From && x.To == y.To && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth)
	case *TEvent:
		y, ok := b.(*TEvent)
		return ok && alphaSameName(string(x.Scope), string(y.Scope), envA, envB) && x.ID == y.ID && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth)
	case *TAudio:
		y, ok := b.(*TAudio)
		return ok && x.Kind == y.Kind && equalNatAlpha(x.Rate, y.Rate, envA, envB) && equalNatAlpha(x.Channels, y.Channels, envA, envB) && equalNatAlpha(x.Frames, y.Frames, envA, envB)
	case *TCodec:
		y, ok := b.(*TCodec)
		return ok && x.DescID == y.DescID && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth) && equalTypeAlpha(x.Alphabet, y.Alphabet, envA, envB, depth) && equalNatAlpha(x.Low, y.Low, envA, envB) && equalNatAlpha(x.High, y.High, envA, envB)
	case *TPreserved:
		y, ok := b.(*TPreserved)
		return ok && x.DescID == y.DescID && equalTypeAlpha(x.Elem, y.Elem, envA, envB, depth)
	case *TDecodedEvent:
		y, ok := b.(*TDecodedEvent)
		return ok && *x == *y
	case *TSimulatedReceipt:
		y, ok := b.(*TSimulatedReceipt)
		return ok && *x == *y
	default:
		return false
	}
}

// SortRowFields sorts fields by Name and returns duplicate name if any.
func SortRowFields(fields []RowField) ([]RowField, string) {
	cp := make([]RowField, len(fields))
	copy(cp, fields)
	sort.Slice(cp, func(i, j int) bool { return cp[i].Name < cp[j].Name })
	for i := 1; i < len(cp); i++ {
		if cp[i].Name == cp[i-1].Name {
			return nil, cp[i].Name
		}
	}
	return cp, ""
}

// IsData reports whether t satisfies the closed Data predicate (without resolving nominal bodies).
// For TNominal, it trusts Derives[PredData] populated by the checker.
func IsData(t Type) bool {
	t, _ = UnwrapLabel(Deref(t))
	switch x := t.(type) {
	case *TPrim, *TQuantity, *TFin, *TBytes, *TInstant, *TAudio, *TCodec, *TPreserved, *TDecodedEvent:
		return true
	case *TVar:
		return x.Kind.Tag == KindData || x.Predicates[PredData]
	case *TSeq:
		return IsData(x.Elem)
	case *TTuple:
		for _, e := range x.Elems {
			if !IsData(e) {
				return false
			}
		}
		return true
	case *TRecord:
		for _, f := range x.Fields {
			if !IsData(f.Type) {
				return false
			}
		}
		return true
	case *TOption:
		return IsData(x.Elem)
	case *TResult:
		return IsData(x.Ok) && IsData(x.Err)
	case *TNominal:
		if x.ID.Module == CustodyIssuerModule {
			return false
		}
		return x.Derives[PredData]
	case *TIndex:
		return IsData(x.Key) && IsData(x.Value)
	case *TSet:
		return IsData(x.Key)
	case *TTree:
		return IsData(x.Elem)
	case *TExists:
		return x.Binder.Kind.Tag != KindScope && IsData(x.Body)
	default:
		// Functions, Ref, Answer, Tail, Endpoint, Actor, Ticket, Round, Reply, Tally,
		// Permit, Writer, Owner, Start, Proposal, Head, Credential, Reservation,
		// Snapshot, Patch, Event, SimulatedReceipt are NOT Data.
		return false
	}
}
