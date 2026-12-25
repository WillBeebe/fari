package spec

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Kind classifies a static type-level parameter (Chapter 01).
type KindTag uint8

const (
	KindType KindTag = iota
	KindData         // shorthand for Type where Data(T)
	KindNat
	KindDim
	KindRow
	KindEffects
	KindLabel
	KindScope
	KindState
)

// Kind is a static parameter kind; Protocol is set only for KindState.
type Kind struct {
	Tag      KindTag `json:"tag"`
	Protocol string  `json:"protocol,omitempty"`
}

func (k Kind) String() string {
	switch k.Tag {
	case KindType:
		return "Type"
	case KindData:
		return "Data"
	case KindNat:
		return "Nat"
	case KindDim:
		return "Dim"
	case KindRow:
		return "Row"
	case KindEffects:
		return "Effects"
	case KindLabel:
		return "Label"
	case KindScope:
		return "Scope"
	case KindState:
		return fmt.Sprintf("State<%s>", k.Protocol)
	default:
		return fmt.Sprintf("Kind(%d)", k.Tag)
	}
}

// Equal reports whether two kinds match.
func (k Kind) Equal(other Kind) bool {
	return k.Tag == other.Tag && k.Protocol == other.Protocol
}

// PredicateKind is a closed, compiler-derived structural predicate (Chapter 01).
type PredicateKind string

const (
	PredCopy  PredicateKind = "Copy"
	PredDrop  PredicateKind = "Drop"
	PredData  PredicateKind = "Data"
	PredEq    PredicateKind = "Eq"
	PredOrd   PredicateKind = "Ord"
	PredLacks PredicateKind = "Lacks"
)

// UseDiscipline classifies copy/drop rules for a value (Chapter 04).
type UseDiscipline uint8

const (
	UseReusable UseDiscipline = iota // Copy=yes, Drop=yes
	UseAffine                        // Copy=no,  Drop=yes
	UseLinear                        // Copy=no,  Drop=no
)

func (u UseDiscipline) CanCopy() bool { return u == UseReusable }
func (u UseDiscipline) CanDrop() bool { return u != UseLinear }

// Combine returns the strictest use discipline across components of a product/sum.
func (u UseDiscipline) Combine(other UseDiscipline) UseDiscipline {
	if other > u {
		return other
	}
	return u
}

func (u UseDiscipline) String() string {
	switch u {
	case UseReusable:
		return "reusable"
	case UseAffine:
		return "affine"
	case UseLinear:
		return "linear"
	default:
		return "unknown"
	}
}

// Standard base dimensions (Chapter 03).
const (
	DimBaseMS        = "ms"
	DimBaseBytes     = "bytes"
	DimBaseItems     = "items"
	DimBaseSymbols   = "symbols"
	DimBasePCMFrames = "pcm_frames"
	DimBasePercent   = "percent"
)

// DimEntry is one nonzero base exponent in a normalized free abelian group dimension.
type DimEntry struct {
	Base string `json:"base"`
	Exp  int    `json:"exp"`
}

// Dim is a canonical free abelian group dimension expression.
// Var is nonempty only when representing a rigid dimension variable.
type Dim struct {
	Var     string     `json:"var,omitempty"`
	Entries []DimEntry `json:"entries,omitempty"` // sorted by Base, all Exp != 0
}

// DimOne returns the dimensionless unit One.
func DimOne() Dim { return Dim{} }

// DimBase returns a dimension with exponent 1 on base.
func DimBase(base string) Dim { return Dim{Entries: []DimEntry{{Base: base, Exp: 1}}} }

// DimVar returns a rigid dimension variable.
func DimVar(name string) Dim { return Dim{Var: name} }

// IsOne reports whether d is the identity dimension One.
func (d Dim) IsOne() bool { return d.Var == "" && len(d.Entries) == 0 }

// IsPercent reports whether d is the distinguished scalar Percent.
func (d Dim) IsPercent() bool {
	return d.Var == "" && len(d.Entries) == 1 && d.Entries[0].Base == DimBasePercent && d.Entries[0].Exp == 1
}

// NormalizeDim combines entries, sorts by base, and drops zero exponents.
func NormalizeDim(entries []DimEntry) Dim {
	m := make(map[string]int, len(entries))
	for _, e := range entries {
		m[e.Base] += e.Exp
	}
	out := make([]DimEntry, 0, len(m))
	for k, v := range m {
		if v != 0 {
			out = append(out, DimEntry{Base: k, Exp: v})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Base < out[j].Base })
	return Dim{Entries: out}
}

// Mul multiplies two dimensions (adding exponents).
func (d Dim) Mul(other Dim) Dim {
	entries := make([]DimEntry, 0, len(d.Entries)+len(other.Entries))
	entries = append(entries, d.Entries...)
	entries = append(entries, other.Entries...)
	if d.Var != "" {
		entries = append(entries, DimEntry{Base: "$" + d.Var, Exp: 1})
	}
	if other.Var != "" {
		entries = append(entries, DimEntry{Base: "$" + other.Var, Exp: 1})
	}
	res := NormalizeDim(entries)
	if len(res.Entries) == 1 && strings.HasPrefix(res.Entries[0].Base, "$") && res.Entries[0].Exp == 1 {
		return DimVar(res.Entries[0].Base[1:])
	}
	return res
}

// Div divides d by other (subtracting exponents).
func (d Dim) Div(other Dim) Dim {
	inv := make([]DimEntry, 0, len(other.Entries)+1)
	for _, e := range other.Entries {
		inv = append(inv, DimEntry{Base: e.Base, Exp: -e.Exp})
	}
	if other.Var != "" {
		inv = append(inv, DimEntry{Base: "$" + other.Var, Exp: -1})
	}
	return d.Mul(Dim{Entries: inv})
}

// Equal reports canonical dimension equality.
func (d Dim) Equal(other Dim) bool {
	if d.Var != other.Var || len(d.Entries) != len(other.Entries) {
		return false
	}
	for i := range d.Entries {
		if d.Entries[i] != other.Entries[i] {
			return false
		}
	}
	return true
}

func (d Dim) String() string {
	if d.Var != "" {
		return d.Var
	}
	if len(d.Entries) == 0 {
		return "One"
	}
	if d.IsPercent() {
		return "Percent"
	}
	parts := make([]string, len(d.Entries))
	for i, e := range d.Entries {
		if e.Exp == 1 {
			parts[i] = e.Base
		} else {
			parts[i] = fmt.Sprintf("%s^%d", e.Base, e.Exp)
		}
	}
	return strings.Join(parts, "*")
}

// Canon converts d into a canonical tree node.
func (d Dim) Canon() CanonNode {
	if d.Var != "" {
		return CList(CText("dim_var"), CText(d.Var))
	}
	ch := make([]CanonNode, 0, 1+len(d.Entries))
	ch = append(ch, CText("dim"))
	for _, e := range d.Entries {
		ch = append(ch, CList(CText(e.Base), CInt(int64(e.Exp))))
	}
	return CList(ch...)
}

// NatTerm is one nonzero coefficient*var term in a normalized affine NatExpr.
type NatTerm struct {
	Var   string
	Coeff *big.Int
}

// NatExpr is a normalized affine linear expression over rigid Nat variables:
// Const + sum_i (Terms[i].Coeff * Terms[i].Var), sorted by Var with no zero coeffs.
// Nonlinear products are intentionally excluded from NatExpr (Chapter 03).
type NatExpr struct {
	Const *big.Int
	Terms []NatTerm
}

// NatConst builds a constant NatExpr from a uint64.
func NatConst(v uint64) NatExpr {
	return NatExpr{Const: new(big.Int).SetUint64(v)}
}

// NatInt builds a constant NatExpr from an int64.
func NatInt(v int64) NatExpr {
	return NatExpr{Const: big.NewInt(v)}
}

// NatBig builds a constant NatExpr from a copy of v.
func NatBig(v *big.Int) NatExpr {
	if v == nil {
		return NatConst(0)
	}
	return NatExpr{Const: new(big.Int).Set(v)}
}

// NatVar builds 1*name.
func NatVar(name string) NatExpr {
	return NatExpr{Const: big.NewInt(0), Terms: []NatTerm{{Var: name, Coeff: big.NewInt(1)}}}
}

func (n NatExpr) constVal() *big.Int {
	if n.Const == nil {
		return new(big.Int)
	}
	return new(big.Int).Set(n.Const)
}

// Clone returns a deep copy of n.
func (n NatExpr) Clone() NatExpr {
	out := NatExpr{Const: n.constVal()}
	if len(n.Terms) > 0 {
		out.Terms = make([]NatTerm, len(n.Terms))
		for i, t := range n.Terms {
			out.Terms[i] = NatTerm{Var: t.Var, Coeff: new(big.Int).Set(t.Coeff)}
		}
	}
	return out
}

// NormalizeNat merges duplicate variables, sorts by Var, and strips zero terms.
func NormalizeNat(c *big.Int, terms []NatTerm) NatExpr {
	cv := new(big.Int)
	if c != nil {
		cv.Set(c)
	}
	m := make(map[string]*big.Int, len(terms))
	for _, t := range terms {
		if t.Coeff == nil || t.Coeff.Sign() == 0 {
			continue
		}
		if cur, ok := m[t.Var]; ok {
			cur.Add(cur, t.Coeff)
		} else {
			m[t.Var] = new(big.Int).Set(t.Coeff)
		}
	}
	out := make([]NatTerm, 0, len(m))
	for k, v := range m {
		if v.Sign() != 0 {
			out = append(out, NatTerm{Var: k, Coeff: v})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Var < out[j].Var })
	return NatExpr{Const: cv, Terms: out}
}

// IsConst reports whether n has no variable terms, returning its exact value.
func (n NatExpr) IsConst() (*big.Int, bool) {
	if len(n.Terms) != 0 {
		return nil, false
	}
	return n.constVal(), true
}

// Add returns n + other.
func (n NatExpr) Add(other NatExpr) NatExpr {
	c := n.constVal()
	c.Add(c, other.constVal())
	ts := make([]NatTerm, 0, len(n.Terms)+len(other.Terms))
	ts = append(ts, n.Terms...)
	ts = append(ts, other.Terms...)
	return NormalizeNat(c, ts)
}

// Sub returns n - other.
func (n NatExpr) Sub(other NatExpr) NatExpr {
	return n.Add(other.Scale(big.NewInt(-1)))
}

// Scale returns k * n.
func (n NatExpr) Scale(k *big.Int) NatExpr {
	if k == nil || k.Sign() == 0 {
		return NatConst(0)
	}
	c := n.constVal()
	c.Mul(c, k)
	ts := make([]NatTerm, len(n.Terms))
	for i, t := range n.Terms {
		ts[i] = NatTerm{Var: t.Var, Coeff: new(big.Int).Mul(t.Coeff, k)}
	}
	return NormalizeNat(c, ts)
}

// MulAffine multiplies n and other if at least one is constant; otherwise returns ok=false.
func (n NatExpr) MulAffine(other NatExpr) (NatExpr, bool) {
	if c, ok := n.IsConst(); ok {
		return other.Scale(c), true
	}
	if c, ok := other.IsConst(); ok {
		return n.Scale(c), true
	}
	return NatExpr{}, false
}

// Equal reports definitional affine equality (e.g. 2*N+3 == N+3+N).
func (n NatExpr) Equal(other NatExpr) bool {
	if n.constVal().Cmp(other.constVal()) != 0 || len(n.Terms) != len(other.Terms) {
		return false
	}
	for i := range n.Terms {
		if n.Terms[i].Var != other.Terms[i].Var || n.Terms[i].Coeff.Cmp(other.Terms[i].Coeff) != 0 {
			return false
		}
	}
	return true
}

// CoeffOf returns the coefficient of v (0 if absent).
func (n NatExpr) CoeffOf(v string) *big.Int {
	for _, t := range n.Terms {
		if t.Var == v {
			return new(big.Int).Set(t.Coeff)
		}
	}
	return new(big.Int)
}

// Vars returns the sorted variable names occurring in n.
func (n NatExpr) Vars() []string {
	out := make([]string, len(n.Terms))
	for i, t := range n.Terms {
		out[i] = t.Var
	}
	return out
}

// Subst substitutes variables using env.
func (n NatExpr) Subst(env map[string]NatExpr) NatExpr {
	res := NatExpr{Const: n.constVal()}
	for _, t := range n.Terms {
		if rep, ok := env[t.Var]; ok {
			res = res.Add(rep.Scale(t.Coeff))
		} else {
			res = res.Add(NatExpr{Const: big.NewInt(0), Terms: []NatTerm{{Var: t.Var, Coeff: new(big.Int).Set(t.Coeff)}}})
		}
	}
	return res
}

// CheckCoeffBits returns false if the constant or any coefficient exceeds maxBits magnitude.
func (n NatExpr) CheckCoeffBits(maxBits int) bool {
	if n.Const != nil && n.Const.BitLen() > maxBits {
		return false
	}
	for _, t := range n.Terms {
		if t.Coeff != nil && t.Coeff.BitLen() > maxBits {
			return false
		}
	}
	return true
}

func writeBigAbs(b *strings.Builder, v *big.Int) {
	if v == nil {
		b.WriteByte('0')
		return
	}
	if v.IsInt64() {
		x := v.Int64()
		if x != math.MinInt64 {
			if x < 0 {
				x = -x
			}
			var buf [24]byte
			b.Write(strconv.AppendInt(buf[:0], x, 10))
			return
		}
	}
	b.WriteString(new(big.Int).Abs(v).String())
}

func (n NatExpr) writeTo(b *strings.Builder) {
	if len(n.Terms) == 0 {
		if n.Const == nil {
			b.WriteByte('0')
			return
		}
		if n.Const.IsInt64() {
			var buf [24]byte
			b.Write(strconv.AppendInt(buf[:0], n.Const.Int64(), 10))
			return
		}
		b.WriteString(n.Const.String())
		return
	}
	first := true
	for _, t := range n.Terms {
		sgn := t.Coeff.Sign()
		if !first {
			if sgn < 0 {
				b.WriteString(" - ")
			} else {
				b.WriteString(" + ")
			}
		} else if sgn < 0 {
			b.WriteByte('-')
		}
		if t.Coeff.IsInt64() {
			c := t.Coeff.Int64()
			if c == 1 || c == -1 {
				b.WriteString(t.Var)
			} else {
				writeBigAbs(b, t.Coeff)
				b.WriteByte('*')
				b.WriteString(t.Var)
			}
		} else {
			writeBigAbs(b, t.Coeff)
			b.WriteByte('*')
			b.WriteString(t.Var)
		}
		first = false
	}
	if n.Const != nil {
		if sgn := n.Const.Sign(); sgn > 0 {
			b.WriteString(" + ")
			writeBigAbs(b, n.Const)
		} else if sgn < 0 {
			b.WriteString(" - ")
			writeBigAbs(b, n.Const)
		}
	}
}

func (n NatExpr) String() string {
	if len(n.Terms) == 0 {
		if n.Const == nil {
			return "0"
		}
		if n.Const.IsInt64() {
			return strconv.FormatInt(n.Const.Int64(), 10)
		}
		return n.Const.String()
	}
	var b strings.Builder
	n.writeTo(&b)
	return b.String()
}

// Canon converts n into a canonical tree node.
func (n NatExpr) Canon() CanonNode {
	ch := make([]CanonNode, 0, 2+len(n.Terms))
	ch = append(ch, CText("nat"), CBigInt(n.constVal()))
	for _, t := range n.Terms {
		ch = append(ch, CList(CText(t.Var), CBigInt(t.Coeff)))
	}
	return CList(ch...)
}

// LabelKind represents a reader-policy lattice element (Chapter 04).
// Public is the universe (top), NoReaders is empty (bottom).
// Information flows from L to M iff M subseteq L.
type LabelKind uint8

const (
	LabelPublic LabelKind = iota
	LabelSet
	LabelNoReaders
	LabelVar
)

// Label is a reader policy over declared principals.
type Label struct {
	Kind    LabelKind `json:"kind"`
	Readers []string  `json:"readers,omitempty"` // sorted unique principals when LabelSet
	Var     string    `json:"var,omitempty"`     // rigid label var when LabelVar
}

func PublicLabel() Label      { return Label{Kind: LabelPublic} }
func NoReadersLabel() Label   { return Label{Kind: LabelNoReaders} }
func VarLabel(v string) Label { return Label{Kind: LabelVar, Var: v} }

// SetLabel returns a canonical Label over the given principal names.
func SetLabel(readers ...string) Label {
	if len(readers) == 0 {
		return NoReadersLabel()
	}
	m := make(map[string]struct{}, len(readers))
	for _, r := range readers {
		if r == "Public" {
			return PublicLabel()
		}
		m[r] = struct{}{}
	}
	out := make([]string, 0, len(m))
	for r := range m {
		out = append(out, r)
	}
	sort.Strings(out)
	return Label{Kind: LabelSet, Readers: out}
}

// FlowsTo reports whether information labeled l may flow to audience dst (dst subseteq l).
func (l Label) FlowsTo(dst Label) bool {
	if l.Kind == LabelPublic || dst.Kind == LabelNoReaders {
		return true
	}
	if l.Kind == LabelNoReaders {
		return dst.Kind == LabelNoReaders
	}
	if dst.Kind == LabelPublic {
		return l.Kind == LabelPublic
	}
	if l.Kind == LabelVar || dst.Kind == LabelVar {
		return l.Kind == LabelVar && dst.Kind == LabelVar && l.Var == dst.Var
	}
	// Check every reader in dst is in l.
	for _, r := range dst.Readers {
		i := sort.SearchStrings(l.Readers, r)
		if i >= len(l.Readers) || l.Readers[i] != r {
			return false
		}
	}
	return true
}

// Meet intersects allowed reader sets (combining two observations).
func (l Label) Meet(other Label) Label {
	if l.Kind == LabelPublic {
		return other
	}
	if other.Kind == LabelPublic {
		return l
	}
	if l.Kind == LabelNoReaders || other.Kind == LabelNoReaders {
		return NoReadersLabel()
	}
	if l.Kind == LabelVar || other.Kind == LabelVar {
		if l.Equal(other) {
			return l
		}
		return NoReadersLabel()
	}
	var out []string
	i, j := 0, 0
	for i < len(l.Readers) && j < len(other.Readers) {
		switch {
		case l.Readers[i] == other.Readers[j]:
			out = append(out, l.Readers[i])
			i++
			j++
		case l.Readers[i] < other.Readers[j]:
			i++
		default:
			j++
		}
	}
	return SetLabel(out...)
}

// Equal reports whether two labels are identical.
func (l Label) Equal(other Label) bool {
	if l.Kind != other.Kind || l.Var != other.Var || len(l.Readers) != len(other.Readers) {
		return false
	}
	for i := range l.Readers {
		if l.Readers[i] != other.Readers[i] {
			return false
		}
	}
	return true
}

func (l Label) String() string {
	switch l.Kind {
	case LabelPublic:
		return "Public"
	case LabelNoReaders:
		return "NoReaders"
	case LabelVar:
		return l.Var
	case LabelSet:
		if len(l.Readers) == 1 {
			return l.Readers[0]
		}
		return "{" + strings.Join(l.Readers, ",") + "}"
	default:
		return "Label?"
	}
}

// Canon converts l into a canonical tree node.
func (l Label) Canon() CanonNode {
	switch l.Kind {
	case LabelPublic:
		return CList(CText("label_public"))
	case LabelNoReaders:
		return CList(CText("label_none"))
	case LabelVar:
		return CList(CText("label_var"), CText(l.Var))
	default:
		ch := make([]CanonNode, 0, 1+len(l.Readers))
		ch = append(ch, CText("label_set"))
		for _, r := range l.Readers {
			ch = append(ch, CText(r))
		}
		return CList(ch...)
	}
}

// ScopeID is a rigid, generative scope identity (dialogue, mesh, clock, seat, round, issuer).
type ScopeID string

// OriginID identifies a live affine or linear resource stably across moves.
type OriginID string

// EffectKind names one of the 13 built-in Fari 4 effects (Chapter 04).
type EffectKind string

const (
	EffRead      EffectKind = "read"
	EffPropose   EffectKind = "propose"
	EffCommit    EffectKind = "commit"
	EffSend      EffectKind = "send"
	EffAwait     EffectKind = "await"
	EffSupervise EffectKind = "supervise"
	EffClock     EffectKind = "clock"
	EffPresent   EffectKind = "present"
	EffPlay      EffectKind = "play"
	EffRecord    EffectKind = "record"
	EffPublish   EffectKind = "publish"
	EffFail      EffectKind = "fail"
	EffRelease   EffectKind = "release"
)

// Effect is a single indexed effect entry (e.g. send<C>, fail<Code>).
type Effect struct {
	Kind  EffectKind `json:"kind"`
	Index string     `json:"index,omitempty"`
}

func (e Effect) String() string {
	if e.Index == "" {
		return string(e.Kind)
	}
	return fmt.Sprintf("%s<%s>", e.Kind, e.Index)
}

// EffectRow is a canonical sorted set of effects with at most one open tail variable.
type EffectRow struct {
	Items []Effect `json:"items,omitempty"`
	Tail  string   `json:"tail,omitempty"`
}

// PureEffects returns the empty closed effect row {}.
func PureEffects() EffectRow { return EffectRow{} }

// NewEffectRow normalizes, deduplicates, and sorts items.
func NewEffectRow(items []Effect, tail string) EffectRow {
	if len(items) == 0 {
		return EffectRow{Tail: tail}
	}
	cp := make([]Effect, len(items))
	copy(cp, items)
	sort.Slice(cp, func(i, j int) bool {
		if cp[i].Kind != cp[j].Kind {
			return cp[i].Kind < cp[j].Kind
		}
		return cp[i].Index < cp[j].Index
	})
	out := cp[:0]
	for _, e := range cp {
		if len(out) == 0 || out[len(out)-1] != e {
			out = append(out, e)
		}
	}
	return EffectRow{Items: out, Tail: tail}
}

// IsPure reports whether the effect row is closed and empty.
func (r EffectRow) IsPure() bool { return len(r.Items) == 0 && r.Tail == "" }

// Contains reports whether e is explicitly in r.Items.
func (r EffectRow) Contains(e Effect) bool {
	for _, x := range r.Items {
		if x == e {
			return true
		}
		// Match wildcard/unindexed effect if declared without index.
		if x.Kind == e.Kind && x.Index == "" {
			return true
		}
	}
	return false
}

// Union returns r ∪ other; reports ok=false if two distinct open tails cannot be joined.
func (r EffectRow) Union(other EffectRow) (EffectRow, bool) {
	tail := r.Tail
	if other.Tail != "" {
		if tail != "" && tail != other.Tail {
			return EffectRow{}, false
		}
		tail = other.Tail
	}
	all := make([]Effect, 0, len(r.Items)+len(other.Items))
	all = append(all, r.Items...)
	all = append(all, other.Items...)
	return NewEffectRow(all, tail), true
}

// SubrowOf reports whether every effect in r is admitted by upper.
func (r EffectRow) SubrowOf(upper EffectRow) bool {
	for _, e := range r.Items {
		if !upper.Contains(e) {
			return false
		}
	}
	if r.Tail != "" && r.Tail != upper.Tail {
		return false
	}
	return true
}

// WithoutFail removes fail<code> from r.
func (r EffectRow) WithoutFail(code string) EffectRow {
	var out []Effect
	for _, e := range r.Items {
		if e.Kind == EffFail && (code == "" || e.Index == code) {
			continue
		}
		out = append(out, e)
	}
	return EffectRow{Items: out, Tail: r.Tail}
}

// Equal reports canonical equality.
func (r EffectRow) Equal(other EffectRow) bool {
	if r.Tail != other.Tail || len(r.Items) != len(other.Items) {
		return false
	}
	for i := range r.Items {
		if r.Items[i] != other.Items[i] {
			return false
		}
	}
	return true
}

func (r EffectRow) String() string {
	parts := make([]string, 0, len(r.Items)+1)
	for _, e := range r.Items {
		parts = append(parts, e.String())
	}
	if r.Tail != "" {
		parts = append(parts, ".."+r.Tail)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// Canon converts r into a canonical tree node.
func (r EffectRow) Canon() CanonNode {
	ch := make([]CanonNode, 0, 2+len(r.Items))
	ch = append(ch, CText("effects"))
	for _, e := range r.Items {
		ch = append(ch, CList(CText(string(e.Kind)), CText(e.Index)))
	}
	ch = append(ch, CText(r.Tail))
	return CList(ch...)
}

// ConstraintTag classifies a constraint in the decidable index fragment (Chapter 03).
type ConstraintTag uint8

const (
	ConTrue ConstraintTag = iota
	ConFalse
	ConLeq // Left <= Right
	ConEq  // Left == Right
	ConNeq // Left != Right
	ConMod // Left mod Mod == Rem (Mod > 0, 0 <= Rem < Mod)
	ConAnd
	ConOr
	ConNot
)

// Constraint is a formula in the affine arithmetic / modular constraint fragment.
type Constraint struct {
	Tag      ConstraintTag
	Left     NatExpr
	Right    NatExpr
	Mod      int64
	Rem      int64
	Children []Constraint
}

func CTrue() Constraint                     { return Constraint{Tag: ConTrue} }
func CFalse() Constraint                    { return Constraint{Tag: ConFalse} }
func CLeq(a, b NatExpr) Constraint          { return Constraint{Tag: ConLeq, Left: a, Right: b} }
func CLt(a, b NatExpr) Constraint           { return Constraint{Tag: ConLeq, Left: a.Add(NatConst(1)), Right: b} }
func CGeq(a, b NatExpr) Constraint          { return Constraint{Tag: ConLeq, Left: b, Right: a} }
func CEq(a, b NatExpr) Constraint           { return Constraint{Tag: ConEq, Left: a, Right: b} }
func CNeq(a, b NatExpr) Constraint          { return Constraint{Tag: ConNeq, Left: a, Right: b} }
func CMod(a NatExpr, m, r int64) Constraint { return Constraint{Tag: ConMod, Left: a, Mod: m, Rem: r} }
func CAnd(cs ...Constraint) Constraint      { return Constraint{Tag: ConAnd, Children: cs} }
func COr(cs ...Constraint) Constraint       { return Constraint{Tag: ConOr, Children: cs} }
func CNot(c Constraint) Constraint          { return Constraint{Tag: ConNot, Children: []Constraint{c}} }

func (c Constraint) writeTo(b *strings.Builder) {
	switch c.Tag {
	case ConTrue:
		b.WriteString("true")
	case ConFalse:
		b.WriteString("false")
	case ConLeq:
		c.Left.writeTo(b)
		b.WriteString(" <= ")
		c.Right.writeTo(b)
	case ConEq:
		c.Left.writeTo(b)
		b.WriteString(" == ")
		c.Right.writeTo(b)
	case ConNeq:
		c.Left.writeTo(b)
		b.WriteString(" != ")
		c.Right.writeTo(b)
	case ConMod:
		c.Left.writeTo(b)
		b.WriteString(" mod ")
		var buf [24]byte
		b.Write(strconv.AppendInt(buf[:0], c.Mod, 10))
		b.WriteString(" == ")
		b.Write(strconv.AppendInt(buf[:0], c.Rem, 10))
	case ConAnd:
		b.WriteByte('(')
		for i, ch := range c.Children {
			if i > 0 {
				b.WriteString(" and ")
			}
			ch.writeTo(b)
		}
		b.WriteByte(')')
	case ConOr:
		b.WriteByte('(')
		for i, ch := range c.Children {
			if i > 0 {
				b.WriteString(" or ")
			}
			ch.writeTo(b)
		}
		b.WriteByte(')')
	case ConNot:
		if len(c.Children) == 1 {
			b.WriteString("not(")
			c.Children[0].writeTo(b)
			b.WriteByte(')')
		} else {
			b.WriteString("not()")
		}
	default:
		b.WriteString("constraint?")
	}
}

func (c Constraint) String() string {
	switch c.Tag {
	case ConTrue:
		return "true"
	case ConFalse:
		return "false"
	case ConNot:
		if len(c.Children) != 1 {
			return "not()"
		}
	default:
		if c.Tag > ConNot {
			return "constraint?"
		}
	}
	var b strings.Builder
	c.writeTo(&b)
	return b.String()
}

// Canon converts a constraint into a canonical tree node.
func (c Constraint) Canon() CanonNode {
	switch c.Tag {
	case ConTrue:
		return CList(CText("con_true"))
	case ConFalse:
		return CList(CText("con_false"))
	case ConLeq:
		return CList(CText("con_leq"), c.Left.Canon(), c.Right.Canon())
	case ConEq:
		return CList(CText("con_eq"), c.Left.Canon(), c.Right.Canon())
	case ConNeq:
		return CList(CText("con_neq"), c.Left.Canon(), c.Right.Canon())
	case ConMod:
		return CList(CText("con_mod"), c.Left.Canon(), CInt(c.Mod), CInt(c.Rem))
	case ConAnd, ConOr, ConNot:
		tag := "con_and"
		if c.Tag == ConOr {
			tag = "con_or"
		} else if c.Tag == ConNot {
			tag = "con_not"
		}
		ch := make([]CanonNode, 0, 1+len(c.Children))
		ch = append(ch, CText(tag))
		for _, k := range c.Children {
			ch = append(ch, k.Canon())
		}
		return CList(ch...)
	default:
		return CList(CText("con_unknown"))
	}
}

// ProofRule identifies a kernel-checkable proof step (Chapter 03).
type ProofRule string

const (
	RuleAxiom           ProofRule = "axiom"
	RuleConstEval       ProofRule = "const_eval"
	RuleNonNegComb      ProofRule = "nonneg_comb"
	RuleDivFloor        ProofRule = "div_floor"
	RuleEqSubst         ProofRule = "eq_subst"
	RuleResidue         ProofRule = "residue"
	RuleExhaustiveSplit ProofRule = "exhaustive_split"
	RuleInterval        ProofRule = "interval"
	RuleCoverage        ProofRule = "coverage"
	RuleNegGoal         ProofRule = "neg_goal"
)

// ProofStep is one checkable deduction step inside a ProofCert.
type ProofStep struct {
	Rule       ProofRule     `json:"rule"`
	Indices    []int         `json:"indices,omitempty"`
	Weights    []string      `json:"weights,omitempty"` // nonnegative decimal big.Int weights
	Var        string        `json:"var,omitempty"`
	Divisor    int64         `json:"divisor,omitempty"`
	Lower      int64         `json:"lower,omitempty"`
	Upper      int64         `json:"upper,omitempty"`
	Conclusion Constraint    `json:"conclusion"`
	Note       string        `json:"note,omitempty"`
	Branches   [][]ProofStep `json:"branches,omitempty"`
}

// ProofCert is a self-contained proof certificate bound to exact premises and goal.
type ProofCert struct {
	ID            string       `json:"id"`
	Premises      []Constraint `json:"premises"`
	Goal          Constraint   `json:"goal"`
	PremiseDigest string       `json:"premise_digest"`
	Steps         []ProofStep  `json:"steps"`
	StepCount     int          `json:"step_count"`
}

// ComputePremiseDigest returns the canonical SHA-256 digest of premises + goal.
func ComputePremiseDigest(premises []Constraint, goal Constraint) (string, error) {
	ch := make([]CanonNode, 0, len(premises)+1)
	for _, p := range premises {
		ch = append(ch, p.Canon())
	}
	return DomainHash(DomainProof, CList(CText("proof_obligation"), CList(ch...), goal.Canon()))
}

// CostSummary is the 4-tuple (C, Delta, P, D) resource summary (Chapter 07).
// Maps are keyed by resource dimension name (e.g. "steps", "bytes", "alloc_bytes",
// "tickets", "actors", "workers", "mounted", "queue:<recipient>").
// DeltaLow/DeltaHigh support interval hulls on joins where branches differ.
type CostSummary struct {
	Cumulative map[string]*big.Int
	DeltaLow   map[string]*big.Int
	DeltaHigh  map[string]*big.Int
	Peak       map[string]*big.Int
	Depth      uint64
}

// ZeroCost returns an initialized zero CostSummary for backward compatibility
// with callers writing maps directly; internal hot paths use CostSummary{} for
// lazy allocation.
func ZeroCost() CostSummary {
	return CostSummary{
		Cumulative: map[string]*big.Int{},
		DeltaLow:   map[string]*big.Int{},
		DeltaHigh:  map[string]*big.Int{},
		Peak:       map[string]*big.Int{},
	}
}

// IsZero reports whether cs has zero Depth and no cost map entries.
func (cs CostSummary) IsZero() bool {
	return cs.Depth == 0 && len(cs.Cumulative) == 0 && len(cs.DeltaLow) == 0 && len(cs.DeltaHigh) == 0 && len(cs.Peak) == 0
}

// Clone deep-copies a CostSummary, allocating maps lazily only when non-empty.
func (cs CostSummary) Clone() CostSummary {
	return CostSummary{
		Cumulative: cloneBigMap(cs.Cumulative),
		DeltaLow:   cloneBigMap(cs.DeltaLow),
		DeltaHigh:  cloneBigMap(cs.DeltaHigh),
		Peak:       cloneBigMap(cs.Peak),
		Depth:      cs.Depth,
	}
}

// emptyCostMap is a shared read-only empty map used by CostSummary.MarshalJSON
// to encode nil maps as {} without allocating. Never mutate or expose it.
var emptyCostMap = map[string]*big.Int{}

// Materialize returns a CostSummary with all four resource maps non-nil,
// allocating only the maps that are currently nil.
func (cs CostSummary) Materialize() CostSummary {
	if cs.Cumulative == nil {
		cs.Cumulative = map[string]*big.Int{}
	}
	if cs.DeltaLow == nil {
		cs.DeltaLow = map[string]*big.Int{}
	}
	if cs.DeltaHigh == nil {
		cs.DeltaHigh = map[string]*big.Int{}
	}
	if cs.Peak == nil {
		cs.Peak = map[string]*big.Int{}
	}
	return cs
}

// MarshalJSON encodes nil resource maps as {} instead of null so lazy
// CostSummary values serialize byte-identically to ZeroCost().
func (cs CostSummary) MarshalJSON() ([]byte, error) {
	type alias CostSummary
	a := alias(cs)
	if a.Cumulative == nil {
		a.Cumulative = emptyCostMap
	}
	if a.DeltaLow == nil {
		a.DeltaLow = emptyCostMap
	}
	if a.DeltaHigh == nil {
		a.DeltaHigh = emptyCostMap
	}
	if a.Peak == nil {
		a.Peak = emptyCostMap
	}
	return json.Marshal(a)
}

func cloneBigMap(src map[string]*big.Int) map[string]*big.Int {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]*big.Int, len(src))
	for k, v := range src {
		if v != nil {
			dst[k] = new(big.Int).Set(v)
		}
	}
	return dst
}

// CostExprTag classifies a symbolic cost expression (nonnegative polynomials, max, sum).
type CostExprTag uint8

const (
	CostConst CostExprTag = iota
	CostVar
	CostAdd
	CostMul
	CostMax
	CostSum
)

// CostExpr is a symbolic expression in the cost language (kept outside type unification).
type CostExpr struct {
	Tag      CostExprTag
	Const    *big.Int
	Var      string
	Children []CostExpr
	BoundVar string
	Limit    *CostExpr
}

// ExitKindTag classifies a control-flow exit kind in ExitMap X (Chapter 02).
type ExitKindTag uint8

const (
	ExitNormal ExitKindTag = iota
	ExitReturn
	ExitBreak
	ExitFail
	ExitAbort
)

// ExitKind keys entries in ExitMap.
type ExitKind struct {
	Tag   ExitKindTag `json:"tag"`
	Label string      `json:"label,omitempty"` // loop label for ExitBreak, code for ExitFail
}

func NormalExit() ExitKind            { return ExitKind{Tag: ExitNormal} }
func ReturnExit() ExitKind            { return ExitKind{Tag: ExitReturn} }
func BreakExit(label string) ExitKind { return ExitKind{Tag: ExitBreak, Label: label} }
func FailExit(code string) ExitKind   { return ExitKind{Tag: ExitFail, Label: code} }
func AbortExit() ExitKind             { return ExitKind{Tag: ExitAbort} }

func (k ExitKind) String() string {
	switch k.Tag {
	case ExitNormal:
		return "normal"
	case ExitReturn:
		return "return"
	case ExitBreak:
		if k.Label == "" {
			return "break"
		}
		return "break:" + k.Label
	case ExitFail:
		if k.Label == "" {
			return "fail"
		}
		return "fail:" + k.Label
	case ExitAbort:
		return "abort"
	default:
		return "exit?"
	}
}

// ResourceEntry records a live affine or linear resource keyed by OriginID in Δ.
type ResourceEntry struct {
	Origin      OriginID
	Binding     string // current variable name holding this origin (may be empty if anonymous temp)
	Type        Type
	Discipline  UseDiscipline
	Scope       ScopeID
	State       string // protocol/owner/stream state tag for compatibility checks
	Span        Span
	UsingSlot   int // >0 if registered in a lexical using cleanup slot
	Consumed    bool
	ConsumedAt  Span
	ConsumedMsg string
}

// ExitState is the post-context for a single reachable exit kind.
type ExitState struct {
	Live        map[OriginID]ResourceEntry
	ResultLabel Label
	PC          Label
	Facts       []Constraint
	Cost        CostSummary
	Dropped     []OriginID // explicit drops inserted on forfeited affine rights at join
}

// NewExitState creates an empty ExitState under control label pc.
func NewExitState(pc Label) ExitState {
	return ExitState{
		Live:        map[OriginID]ResourceEntry{},
		ResultLabel: PublicLabel(),
		PC:          pc,
	}
}

// Clone deep-copies an ExitState.
func (es ExitState) Clone() ExitState {
	var live map[OriginID]ResourceEntry
	if len(es.Live) > 0 {
		live = make(map[OriginID]ResourceEntry, len(es.Live))
		for k, v := range es.Live {
			live[k] = v
		}
	}
	return ExitState{
		Live:        live,
		ResultLabel: es.ResultLabel,
		PC:          es.PC,
		Facts:       append([]Constraint(nil), es.Facts...),
		Cost:        es.Cost.Clone(),
		Dropped:     append([]OriginID(nil), es.Dropped...),
	}
}

// ExitMap maps each reachable ExitKind to its ExitState. Absent keys are unreachable.
type ExitMap map[ExitKind]ExitState

// Clone deep-copies an ExitMap.
func (xm ExitMap) Clone() ExitMap {
	if len(xm) == 0 {
		return nil
	}
	out := make(ExitMap, len(xm))
	for k, v := range xm {
		out[k] = v.Clone()
	}
	return out
}

// SortedKeys returns exit kinds in deterministic order.
func (xm ExitMap) SortedKeys() []ExitKind {
	keys := make([]ExitKind, 0, len(xm))
	for k := range xm {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Tag != keys[j].Tag {
			return keys[i].Tag < keys[j].Tag
		}
		return keys[i].Label < keys[j].Label
	})
	return keys
}
