// Package interp implements the reference small-step / debug-rechecking
// interpreter over spec.ModuleIR (Package H1, docs/fari4/{02-kernel,10-conformance}.md).
//
// Every value and trace event produced by this interpreter carries
// ProvenanceSimulated so a simulated result can never pass as a live receipt.
package interp

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Provenance distinguishes simulated interpreter outputs from live receipts.
type Provenance string

const (
	ProvenanceSimulated Provenance = "simulated"
	ProvenanceLive      Provenance = "live"
)

// Config controls execution limits and debug-rechecking behavior.
type Config struct {
	// MaxSteps overrides Profile.MaxExpandedSteps when > 0.
	MaxSteps uint64
	// MaxTraceEvents caps emitted trace events (default 1024 when <= 0).
	MaxTraceEvents int
	// CheckInvariants enables per-step injective live-origin verification.
	// Use DefaultConfig() for the normative default (true).
	CheckInvariants bool
	// Phrases supplies named phrase sets for ContainsPat matching when not on ModuleIR.
	Phrases map[string][]string
}

// DefaultConfig returns the normative interpreter configuration with
// per-step injective live-origin invariant checking enabled.
func DefaultConfig() Config {
	return Config{
		MaxSteps:        0, // inherit from Profile.MaxExpandedSteps
		MaxTraceEvents:  1024,
		CheckInvariants: true,
	}
}

// ValueKind classifies a runtime value in the Fari 4 small-step interpreter.
type ValueKind uint8

const (
	ValUnit ValueKind = iota
	ValBool
	ValUint
	ValString
	ValBytes
	ValGlyphWord
	ValTuple
	ValList
	ValRecord
	ValCtor
	ValClosure
	ValExistential
	ValHandle
	ValTally
	ValPatch
	ValHedgePlan
)

func (k ValueKind) String() string {
	switch k {
	case ValUnit:
		return "Unit"
	case ValBool:
		return "Bool"
	case ValUint:
		return "Uint"
	case ValString:
		return "String"
	case ValBytes:
		return "Bytes"
	case ValGlyphWord:
		return "GlyphWord"
	case ValTuple:
		return "Tuple"
	case ValList:
		return "List"
	case ValRecord:
		return "Record"
	case ValCtor:
		return "Ctor"
	case ValClosure:
		return "Closure"
	case ValExistential:
		return "Existential"
	case ValHandle:
		return "Handle"
	case ValTally:
		return "Tally"
	case ValPatch:
		return "Patch"
	case ValHedgePlan:
		return "HedgePlan"
	default:
		return fmt.Sprintf("ValueKind(%d)", k)
	}
}

// ClosureVal represents a runtime Fn or Once closure.
type ClosureVal struct {
	Once     bool
	Params   []spec.ParamIR
	Captures map[string]Value
	Body     spec.ExprIR
	Consumed bool
}

// HandleVal represents a linear or affine resource handle (session, writer, ticket, etc.).
type HandleVal struct {
	Kind       string
	State      string
	Scope      spec.ScopeID
	Discharged bool
	Data       []byte
}

// TallyEntry is one member's outcome in a tally round.
type TallyEntry struct {
	Member   string
	Received bool
	Valid    bool
	Vote     string // empty when non-voting (e.g. empty which) or missing
}

// TallyData holds the state of a multi-member tally round (T05-26/T05-27).
type TallyData struct {
	Round    spec.ScopeID
	Members  int
	Received int // R: count of received responses (including empty non-votes)
	Valid    int // V: count of valid non-empty votes
	Counts   map[string]int
	Vetoes   int
	Entries  []TallyEntry
}

// PatchData represents a typed state patch from From to To within Scope.
type PatchData struct {
	Scope spec.ScopeID
	From  string
	To    string
	Steps []string
}

// HedgePlanData represents a bounded hedge plan (arms, keep, depth -> nodes, tickets).
type HedgePlanData struct {
	Arms    uint64
	Keep    uint64
	Depth   uint64
	Nodes   uint64
	Tickets uint64
}

// Value is a runtime value carrying kind, data, optional OriginID, optional Label,
// and Provenance (always ProvenanceSimulated in the reference interpreter).
type Value struct {
	Kind       ValueKind
	Bool       bool
	Uint       uint64
	Dim        spec.Dim
	Str        string
	Bytes      []byte
	Glyphs     []uint16
	Elems      []Value
	Fields     map[string]Value
	Choice     spec.NominalID
	Variant    string
	Tag        uint32
	Closure    *ClosureVal
	Witness    spec.StaticVal
	Inner      *Value
	Handle     *HandleVal
	Tally      *TallyData
	Patch      *PatchData
	HedgePlan  *HedgePlanData
	Origin     spec.OriginID
	Discipline spec.UseDiscipline
	Label      spec.Label
	Provenance Provenance
}

// UnitVal constructs a simulated Unit value.
func UnitVal() Value {
	return Value{Kind: ValUnit, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// BoolVal constructs a simulated Bool value.
func BoolVal(b bool) Value {
	return Value{Kind: ValBool, Bool: b, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// UintVal constructs a simulated dimensionless unsigned integer value.
func UintVal(u uint64) Value {
	return Value{Kind: ValUint, Uint: u, Dim: spec.DimOne(), Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// QuantityVal constructs a simulated dimensioned unsigned integer value.
func QuantityVal(u uint64, dim spec.Dim) Value {
	return Value{Kind: ValUint, Uint: u, Dim: dim, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// StringVal constructs a simulated string value.
func StringVal(s string) Value {
	return Value{Kind: ValString, Str: s, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// BytesVal constructs a simulated byte-slice value.
func BytesVal(b []byte) Value {
	cp := append([]byte(nil), b...)
	return Value{Kind: ValBytes, Bytes: cp, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// GlyphWordVal constructs a simulated glyph word value.
func GlyphWordVal(g []uint16) Value {
	cp := append([]uint16(nil), g...)
	return Value{Kind: ValGlyphWord, Glyphs: cp, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// TupleVal constructs a simulated tuple value.
func TupleVal(elems ...Value) Value {
	cp := append([]Value(nil), elems...)
	return Value{Kind: ValTuple, Elems: cp, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// ListVal constructs a simulated list/sequence value.
func ListVal(elems ...Value) Value {
	cp := append([]Value(nil), elems...)
	return Value{Kind: ValList, Elems: cp, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// RecordVal constructs a simulated record value.
func RecordVal(fields map[string]Value) Value {
	cp := make(map[string]Value, len(fields))
	for k, v := range fields {
		cp[k] = v
	}
	return Value{Kind: ValRecord, Fields: cp, Label: spec.PublicLabel(), Provenance: ProvenanceSimulated}
}

// CtorVal constructs a simulated choice constructor value.
func CtorVal(choice spec.NominalID, variant string, tag uint32, args ...Value) Value {
	cp := append([]Value(nil), args...)
	return Value{
		Kind:       ValCtor,
		Choice:     choice,
		Variant:    variant,
		Tag:        tag,
		Elems:      cp,
		Label:      spec.PublicLabel(),
		Provenance: ProvenanceSimulated,
	}
}

// OkVal constructs a simulated Result::Ok(v).
func OkVal(v Value) Value {
	return CtorVal(spec.NominalID{Name: "Result"}, "Ok", 0, v)
}

// ErrVal constructs a simulated Result::Err(v).
func ErrVal(v Value) Value {
	return CtorVal(spec.NominalID{Name: "Result"}, "Err", 1, v)
}

// SomeVal constructs a simulated Option::Some(v).
func SomeVal(v Value) Value {
	return CtorVal(spec.NominalID{Name: "Option"}, "Some", 1, v)
}

// NoneVal constructs a simulated Option::None.
func NoneVal() Value {
	return CtorVal(spec.NominalID{Name: "Option"}, "None", 0)
}

// LinearHandleVal constructs a simulated linear resource handle with a fresh or given OriginID.
func LinearHandleVal(origin spec.OriginID, kind, state string, scope spec.ScopeID) Value {
	return Value{
		Kind:       ValHandle,
		Handle:     &HandleVal{Kind: kind, State: state, Scope: scope},
		Origin:     origin,
		Discipline: spec.UseLinear,
		Label:      spec.PublicLabel(),
		Provenance: ProvenanceSimulated,
	}
}

// AffineHandleVal constructs a simulated affine resource handle with a fresh or given OriginID.
func AffineHandleVal(origin spec.OriginID, kind, state string, scope spec.ScopeID) Value {
	return Value{
		Kind:       ValHandle,
		Handle:     &HandleVal{Kind: kind, State: state, Scope: scope},
		Origin:     origin,
		Discipline: spec.UseAffine,
		Label:      spec.PublicLabel(),
		Provenance: ProvenanceSimulated,
	}
}

// WithLabel returns a copy of v carrying label l.
func (v Value) WithLabel(l spec.Label) Value {
	v.Label = l
	return v
}

// Equal performs structural value equality (ignoring simulated provenance metadata).
func (v Value) Equal(o Value) bool {
	if v.Kind != o.Kind {
		return false
	}
	switch v.Kind {
	case ValUnit:
		return true
	case ValBool:
		return v.Bool == o.Bool
	case ValUint:
		return v.Uint == o.Uint && v.Dim.Equal(o.Dim)
	case ValString:
		return v.Str == o.Str
	case ValBytes:
		if len(v.Bytes) != len(o.Bytes) {
			return false
		}
		for i := range v.Bytes {
			if v.Bytes[i] != o.Bytes[i] {
				return false
			}
		}
		return true
	case ValGlyphWord:
		if len(v.Glyphs) != len(o.Glyphs) {
			return false
		}
		for i := range v.Glyphs {
			if v.Glyphs[i] != o.Glyphs[i] {
				return false
			}
		}
		return true
	case ValTuple, ValList:
		if len(v.Elems) != len(o.Elems) {
			return false
		}
		for i := range v.Elems {
			if !v.Elems[i].Equal(o.Elems[i]) {
				return false
			}
		}
		return true
	case ValRecord:
		if len(v.Fields) != len(o.Fields) {
			return false
		}
		for k, fv := range v.Fields {
			ov, ok := o.Fields[k]
			if !ok || !fv.Equal(ov) {
				return false
			}
		}
		return true
	case ValCtor:
		if v.Variant != o.Variant || len(v.Elems) != len(o.Elems) {
			return false
		}
		if v.Choice.Name != "" && o.Choice.Name != "" && v.Choice != o.Choice {
			return false
		}
		for i := range v.Elems {
			if !v.Elems[i].Equal(o.Elems[i]) {
				return false
			}
		}
		return true
	case ValExistential:
		if (v.Inner == nil) != (o.Inner == nil) {
			return false
		}
		if v.Inner == nil {
			return v.Witness.Equal(o.Witness)
		}
		return v.Witness.Equal(o.Witness) && v.Inner.Equal(*o.Inner)
	case ValHandle:
		if v.Origin != o.Origin {
			return false
		}
		if (v.Handle == nil) != (o.Handle == nil) {
			return false
		}
		if v.Handle == nil {
			return true
		}
		return v.Handle.Kind == o.Handle.Kind && v.Handle.State == o.Handle.State && v.Handle.Scope == o.Handle.Scope
	case ValTally:
		if (v.Tally == nil) != (o.Tally == nil) {
			return false
		}
		if v.Tally == nil {
			return true
		}
		if v.Tally.Round != o.Tally.Round || v.Tally.Members != o.Tally.Members ||
			v.Tally.Received != o.Tally.Received || v.Tally.Valid != o.Tally.Valid ||
			v.Tally.Vetoes != o.Tally.Vetoes || len(v.Tally.Counts) != len(o.Tally.Counts) {
			return false
		}
		for k, cnt := range v.Tally.Counts {
			if o.Tally.Counts[k] != cnt {
				return false
			}
		}
		return true
	case ValPatch:
		if (v.Patch == nil) != (o.Patch == nil) {
			return false
		}
		if v.Patch == nil {
			return true
		}
		return v.Patch.Scope == o.Patch.Scope && v.Patch.From == o.Patch.From &&
			v.Patch.To == o.Patch.To && slices.Equal(v.Patch.Steps, o.Patch.Steps)
	case ValHedgePlan:
		if (v.HedgePlan == nil) != (o.HedgePlan == nil) {
			return false
		}
		if v.HedgePlan == nil {
			return true
		}
		return *v.HedgePlan == *o.HedgePlan
	default:
		return false
	}
}

// String renders a deterministic human-readable representation of v.
func (v Value) String() string {
	switch v.Kind {
	case ValUnit:
		return "()"
	case ValBool:
		if v.Bool {
			return "true"
		}
		return "false"
	case ValUint:
		if v.Dim.IsOne() || len(v.Dim.Entries) == 0 {
			return fmt.Sprintf("%d", v.Uint)
		}
		return fmt.Sprintf("%d<%s>", v.Uint, v.Dim.String())
	case ValString:
		return fmt.Sprintf("%q", v.Str)
	case ValBytes:
		return fmt.Sprintf("bytes(%x)", v.Bytes)
	case ValGlyphWord:
		return fmt.Sprintf("glyphs(%v)", v.Glyphs)
	case ValTuple:
		ps := make([]string, len(v.Elems))
		for i, e := range v.Elems {
			ps[i] = e.String()
		}
		return "(" + strings.Join(ps, ", ") + ")"
	case ValList:
		ps := make([]string, len(v.Elems))
		for i, e := range v.Elems {
			ps[i] = e.String()
		}
		return "[" + strings.Join(ps, ", ") + "]"
	case ValRecord:
		keys := make([]string, 0, len(v.Fields))
		for k := range v.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		ps := make([]string, 0, len(keys))
		for _, k := range keys {
			ps = append(ps, fmt.Sprintf("%s: %s", k, v.Fields[k].String()))
		}
		return "{" + strings.Join(ps, ", ") + "}"
	case ValCtor:
		if len(v.Elems) == 0 {
			return v.Variant
		}
		ps := make([]string, len(v.Elems))
		for i, e := range v.Elems {
			ps[i] = e.String()
		}
		return fmt.Sprintf("%s(%s)", v.Variant, strings.Join(ps, ", "))
	case ValClosure:
		if v.Closure != nil && v.Closure.Once {
			return "<once-closure>"
		}
		return "<fn-closure>"
	case ValExistential:
		if v.Inner != nil {
			return fmt.Sprintf("pack(%s, %s)", v.Witness.String(), v.Inner.String())
		}
		return fmt.Sprintf("pack(%s)", v.Witness.String())
	case ValHandle:
		if v.Handle != nil {
			return fmt.Sprintf("handle(%s:%s@%s)", v.Handle.Kind, v.Handle.State, v.Origin)
		}
		return fmt.Sprintf("handle(@%s)", v.Origin)
	case ValTally:
		if v.Tally != nil {
			return fmt.Sprintf("tally(N=%d,R=%d,V=%d)", v.Tally.Members, v.Tally.Received, v.Tally.Valid)
		}
		return "tally()"
	case ValPatch:
		if v.Patch != nil {
			return fmt.Sprintf("patch(%s->%s)", v.Patch.From, v.Patch.To)
		}
		return "patch()"
	case ValHedgePlan:
		if v.HedgePlan != nil {
			return fmt.Sprintf("hedge(nodes=%d,tickets=%d)", v.HedgePlan.Nodes, v.HedgePlan.Tickets)
		}
		return "hedge()"
	default:
		return "<value>"
	}
}

// TraceEvent records an observable simulated event emitted during interpretation.
type TraceEvent struct {
	Line       int `json:",omitempty"`
	Seq        int
	Kind       string // "frame", "serve", "cue", "publish", "cleanup", "retry"
	Target     string
	Circuit    spec.ScopeID
	Sender     string
	FrameKind  string
	FrameID    string
	Ref        string
	Glyphs     []uint16
	Payload    *Value
	Route      string
	Message    string
	Simulated  bool
	Provenance Provenance
}

// CostCounters tracks actual runtime work, allocations, frames, retries, and cleanups.
type CostCounters struct {
	Steps      uint64
	AllocBytes uint64
	MaxDepth   uint64
	FramesSent uint64
	Retries    uint64
	Cleanups   uint64
}

// OriginAudit summarizes live-origin verification at the end of execution.
type OriginAudit struct {
	LiveLinear []spec.OriginID
	LiveAffine []spec.OriginID
	Consumed   []spec.OriginID
	Dropped    []spec.OriginID
	StepChecks int
}

// Result is the complete observable outcome of Eval or EvalModule.
type Result struct {
	Value       Value
	Exit        spec.ExitKind
	FailCode    string
	FailMsg     string
	FailPayload *Value
	AbortReason string
	Trace       []TraceEvent
	Served      map[string]Value
	Cost        CostCounters
	Audit       OriginAudit
	Provenance  Provenance
}
