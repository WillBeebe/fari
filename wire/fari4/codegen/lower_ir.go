package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math/big"
	"slices"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/codegen/internal/codegenw5"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
)

// BackendPlanABI names the canonical target-independent plan contract shared
// across Go, Swift 6, JavaScript/TypeScript, Web, and Python backends.
const BackendPlanABI = "fari.plan/1"

// MaxSafeJSInt is the largest integer exactly representable as an IEEE-754
// binary64 JavaScript `number` (2^53 - 1).
const MaxSafeJSInt uint64 = (1 << 53) - 1

// NumericClass classifies an integer/quantity domain for cross-target lowering.
type NumericClass string

const (
	NumericNone   NumericClass = ""
	NumericSafe53 NumericClass = "safe53"
	NumericU64    NumericClass = "u64"
)

// NumericInfo describes exact bounds and cross-language representation class.
type NumericInfo struct {
	Class     NumericClass `json:"class"`
	HasBounds bool         `json:"has_bounds"`
	Min       uint64       `json:"min"`
	Max       uint64       `json:"max"`
	JSType    string       `json:"js_type"`
	Dim       string       `json:"dim,omitempty"`
}

// LineSpec encodes the normative validated UTF-8 single-line contract for `Line`.
type LineSpec struct {
	MinBytes    uint64  `json:"min_bytes"`
	MaxBytes    uint64  `json:"max_bytes"`
	RequireUTF8 bool    `json:"require_utf8"`
	ForbidBytes []uint8 `json:"forbid_bytes"`
}

// PlanTypeRef is a normalized, alias-unwrapped structural description of a Fari 4 type.
type PlanTypeRef struct {
	Repr      string        `json:"repr"`
	Kind      string        `json:"kind"`
	Alphabet  int           `json:"alphabet,omitempty"`
	Numeric   *NumericInfo  `json:"numeric,omitempty"`
	BytesKind string        `json:"bytes_kind,omitempty"`
	MinLen    uint64        `json:"min_len,omitempty"`
	MaxLen    uint64        `json:"max_len,omitempty"`
	HasLen    bool          `json:"has_len,omitempty"`
	Line      *LineSpec     `json:"line,omitempty"`
	Nominal   string        `json:"nominal,omitempty"`
	Elem      *PlanTypeRef  `json:"elem,omitempty"`
	Ok        *PlanTypeRef  `json:"ok,omitempty"`
	Err       *PlanTypeRef  `json:"err,omitempty"`
	Elems     []PlanTypeRef `json:"elems,omitempty"`
	Fields    []PlanField   `json:"fields,omitempty"`
}

// PlanField describes one record or variant payload field in canonical wire/field order.
type PlanField struct {
	Name      string      `json:"name"`
	FieldID   uint32      `json:"field_id"`
	DeclIndex int         `json:"decl_index"`
	Type      PlanTypeRef `json:"type"`
}

// PlanTypeDef is a normalized type alias or opaque nominal type definition.
type PlanTypeDef struct {
	Name    string      `json:"name"`
	Export  bool        `json:"export,omitempty"`
	Opaque  bool        `json:"opaque,omitempty"`
	Params  []string    `json:"params,omitempty"`
	Body    PlanTypeRef `json:"body"`
	Line    *LineSpec   `json:"line,omitempty"`
	Derives []string    `json:"derives,omitempty"`
	Digest  string      `json:"digest,omitempty"`
}

// PlanRecordDef is a normalized nominal record with Fields sorted ascending by FieldID.
type PlanRecordDef struct {
	Name    string                `json:"name"`
	Export  bool                  `json:"export,omitempty"`
	Params  []string              `json:"params,omitempty"`
	Fields  []PlanField           `json:"fields,omitempty"`
	Use     string                `json:"use"`
	Derives []string              `json:"derives,omitempty"`
	Packed1 *spelling.Packed1Plan `json:"packed1,omitempty"`
	Digest  string                `json:"digest,omitempty"`
}

// PlanVariant is one closed choice alternative with a guaranteed 1-based Tag and WireTag.
type PlanVariant struct {
	Name    string      `json:"name"`
	Tag     uint32      `json:"tag"`      // normalized 1-based runtime tag (never 0)
	WireTag uint32      `json:"wire_tag"` // canonical wire/Packed1 tag
	Fields  []PlanField `json:"fields,omitempty"`
	IsGADT  bool        `json:"is_gadt,omitempty"`
}

// PlanChoiceDef is a normalized closed choice declaration with 1-based variant tags.
type PlanChoiceDef struct {
	Name      string                `json:"name"`
	Export    bool                  `json:"export,omitempty"`
	Params    []string              `json:"params,omitempty"`
	IsNullary bool                  `json:"is_nullary,omitempty"`
	IsGADT    bool                  `json:"is_gadt,omitempty"`
	Use       string                `json:"use"`
	Variants  []PlanVariant         `json:"variants,omitempty"`
	Derives   []string              `json:"derives,omitempty"`
	Packed1   *spelling.Packed1Plan `json:"packed1,omitempty"`
	Digest    string                `json:"digest,omitempty"`
}

// PlanProtocolTransition is one canonical session transition in a declared protocol.
type PlanProtocolTransition struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Sender   string `json:"sender"`
	Receiver string `json:"receiver"`
	Act      string `json:"act"`
	Deadline bool   `json:"deadline,omitempty"`
	CodecID  string `json:"codec_id,omitempty"`
	RefLabel string `json:"ref_label,omitempty"`
}

// PlanProtocolRole projects a protocol role into its host-language endpoint contract.
type PlanProtocolRole struct {
	Role           string   `json:"role"`
	IsHost         bool     `json:"is_host,omitempty"`
	OutboundActs   []string `json:"outbound_acts,omitempty"`
	InboundActs    []string `json:"inbound_acts,omitempty"`
	InitialStates  []string `json:"initial_states,omitempty"`
	TerminalStates []string `json:"terminal_states,omitempty"`
	ParticipatesIn int      `json:"participates_in"`
}

// PlanProtocolDef describes a session protocol and its host role projections.
type PlanProtocolDef struct {
	Name        string                   `json:"name"`
	Export      bool                     `json:"export,omitempty"`
	Params      []string                 `json:"params,omitempty"`
	Roles       []string                 `json:"roles,omitempty"`
	HostRoles   []PlanProtocolRole       `json:"host_roles,omitempty"`
	Terminals   []string                 `json:"terminals,omitempty"`
	Transitions []PlanProtocolTransition `json:"transitions,omitempty"`
}

// PlanSchema holds all normalized nominal declarations, Line rules, codecs, and Packed1 plans.
type PlanSchema struct {
	Types        []PlanTypeDef                    `json:"types,omitempty"`
	Records      []PlanRecordDef                  `json:"records,omitempty"`
	Choices      []PlanChoiceDef                  `json:"choices,omitempty"`
	Protocols    []PlanProtocolDef                `json:"protocols,omitempty"`
	Line         *LineSpec                        `json:"line"`
	CodecDescs   []spec.CodecDescriptor           `json:"codec_descs,omitempty"`
	Packed1Plans map[string]*spelling.Packed1Plan `json:"packed1_plans,omitempty"`
}

// PlanParam describes one refrain/decision input parameter.
type PlanParam struct {
	Name string      `json:"name"`
	Type PlanTypeRef `json:"type"`
}

// PlanCaseDAG pairs one IR match node with its compiled coverage report and SwitchDAG.
type PlanCaseDAG struct {
	RefrainName string              `json:"refrain_name"`
	CaseIndex   int                 `json:"case_index"`
	Scrutinees  []string            `json:"scrutinees,omitempty"`
	Coverage    spec.CoverageResult `json:"coverage"`
	DAG         *bounds.SwitchDAG   `json:"dag"`
}

// PlanRefrain summarizes one checked refrain/decision and its lowered SwitchDAGs.
type PlanRefrain struct {
	Name       string        `json:"name"`
	Export     bool          `json:"export,omitempty"`
	IsDecision bool          `json:"is_decision,omitempty"`
	Params     []string      `json:"params,omitempty"`
	Args       []PlanParam   `json:"args,omitempty"`
	Ret        PlanTypeRef   `json:"ret"`
	Effects    []string      `json:"effects,omitempty"`
	EffectTail string        `json:"effect_tail,omitempty"`
	Pure       bool          `json:"pure"`
	Cases      []PlanCaseDAG `json:"cases,omitempty"`
}

// PlanContract is the target-independent canonical JSON contract hashed into
// FARI_CONTRACT_SHA256 so Go, Swift 6, JS, Web, and Python agree byte-for-byte.
type PlanContract struct {
	ABI           string        `json:"abi"`
	Module        string        `json:"module"`
	SourceSHA256  string        `json:"source_sha256"`
	Schema        PlanSchema    `json:"schema"`
	Refrains      []PlanRefrain `json:"refrains,omitempty"`
	TopLevelCases []PlanCaseDAG `json:"top_level_cases,omitempty"`
}

// PlanOptions configures BuildBackendPlan.
type PlanOptions struct {
	Target        spec.TargetKind
	Source        []byte
	SourceDigest  string
	MaxFiniteEnum int
}

// BackendPlan is an immutable, validated multi-target lowering plan built once
// from a checked ModuleIR and shared across Go, Swift, JS, Web, and Python backends.
type BackendPlan struct {
	mod            *spec.ModuleIR
	caps           TargetCaps
	sourceSHA256   string
	planJSON       []byte
	contractSHA256 string
	contract       PlanContract
	caseDAGs       map[*spec.IRCase]*bounds.SwitchDAG
	recordsByName  map[string]PlanRecordDef
	choicesByName  map[string]PlanChoiceDef
	typesByName    map[string]PlanTypeDef
	protosByName   map[string]PlanProtocolDef
}

func (p *BackendPlan) Target() spec.TargetKind {
	if p == nil {
		return ""
	}
	return p.caps.Target
}
func (p *BackendPlan) Caps() TargetCaps {
	if p == nil {
		return TargetCaps{}
	}
	return p.caps.Clone()
}
func (p *BackendPlan) ABI() string {
	if p == nil {
		return ""
	}
	return p.contract.ABI
}
func (p *BackendPlan) ModuleName() string {
	if p == nil {
		return ""
	}
	return p.contract.Module
}
func (p *BackendPlan) SourceSHA256() string {
	if p == nil {
		return ""
	}
	return p.sourceSHA256
}
func (p *BackendPlan) FARIContractSHA256() string {
	if p == nil {
		return ""
	}
	return p.contractSHA256
}
func (p *BackendPlan) PlanJSONBytes() []byte {
	if p == nil {
		return nil
	}
	return bytes.Clone(p.planJSON)
}
func (p *BackendPlan) PlanJSONString() string {
	if p == nil {
		return ""
	}
	return string(p.planJSON)
}
func (p *BackendPlan) ModuleIR() *spec.ModuleIR {
	if p == nil {
		return nil
	}
	return p.mod
}
func (p *BackendPlan) Contract() PlanContract {
	if p == nil {
		return PlanContract{}
	}
	return clonePlanContract(p.contract)
}
func (p *BackendPlan) Schema() PlanSchema {
	if p == nil {
		return PlanSchema{}
	}
	return clonePlanSchema(p.contract.Schema)
}
func (p *BackendPlan) Refrains() []PlanRefrain {
	if p == nil {
		return nil
	}
	return cloneSlice(p.contract.Refrains, clonePlanRefrain)
}

// SwitchDAGFor returns a cloned compiled SwitchDAG for cs if lowered.
func (p *BackendPlan) SwitchDAGFor(cs *spec.IRCase) (*bounds.SwitchDAG, bool) {
	if p == nil || cs == nil {
		return nil, false
	}
	dag, ok := p.caseDAGs[cs]
	if !ok || dag == nil {
		return nil, false
	}
	return cloneSwitchDAG(dag), true
}

// CaseDAG returns a cloned PlanCaseDAG by refrain name (or "<top-level>") and index.
func (p *BackendPlan) CaseDAG(refrainName string, caseIndex int) (*PlanCaseDAG, bool) {
	if p == nil {
		return nil, false
	}
	find := func(list []PlanCaseDAG) (*PlanCaseDAG, bool) {
		for _, c := range list {
			if c.CaseIndex == caseIndex {
				cp := clonePlanCaseDAG(c)
				return &cp, true
			}
		}
		return nil, false
	}
	if refrainName == "<top-level>" || refrainName == "" {
		if found, ok := find(p.contract.TopLevelCases); ok {
			return found, true
		}
	}
	for _, r := range p.contract.Refrains {
		if r.Name == refrainName {
			return find(r.Cases)
		}
	}
	return nil, false
}

// LookupRecord returns a cloned normalized PlanRecordDef by name.
func (p *BackendPlan) LookupRecord(name string) (PlanRecordDef, bool) {
	return lookupClone(p, p.recordsByName, name, clonePlanRecordDef)
}

// LookupChoice returns a cloned normalized PlanChoiceDef by name.
func (p *BackendPlan) LookupChoice(name string) (PlanChoiceDef, bool) {
	return lookupClone(p, p.choicesByName, name, clonePlanChoiceDef)
}

// LookupType returns a cloned normalized PlanTypeDef by name.
func (p *BackendPlan) LookupType(name string) (PlanTypeDef, bool) {
	return lookupClone(p, p.typesByName, name, clonePlanTypeDef)
}

// LookupProtocol returns a cloned normalized PlanProtocolDef by name.
func (p *BackendPlan) LookupProtocol(name string) (PlanProtocolDef, bool) {
	return lookupClone(p, p.protosByName, name, clonePlanProtocolDef)
}

// LookupPacked1 returns a cloned cached Packed1Plan by type key (name or repr).
func (p *BackendPlan) LookupPacked1(typeKey string) (*spelling.Packed1Plan, bool) {
	if p == nil || p.contract.Schema.Packed1Plans == nil {
		return nil, false
	}
	return lookupClone(p, p.contract.Schema.Packed1Plans, typeKey, clonePacked1Plan)
}

// Validate re-checks all target admission, schema, hash, and SwitchDAG invariants.
func (p *BackendPlan) Validate() *spec.Diag { return ValidatePlan(p) }

func lookupClone[T any](p *BackendPlan, m map[string]T, key string, fn func(T) T) (T, bool) {
	var zero T
	if p == nil || m == nil {
		return zero, false
	}
	v, ok := m[key]
	if !ok {
		return zero, false
	}
	return fn(v), true
}

// ClassifyNumericRange classifies [low, high] into safe53 (<= MaxSafeJSInt) or u64.
func ClassifyNumericRange(low, high spec.NatExpr, dim spec.Dim) NumericInfo {
	info := NumericInfo{Class: NumericU64, JSType: "bigint"}
	if !dim.IsOne() && dim.String() != "" {
		info.Dim = dim.String()
	}
	lo, lok := low.IsConst()
	hi, hok := high.IsConst()
	if lok && hok && lo.Sign() >= 0 && lo.IsUint64() && hi.Sign() >= 0 && hi.IsUint64() {
		info.HasBounds = true
		info.Min, info.Max = lo.Uint64(), hi.Uint64()
		if info.Max <= MaxSafeJSInt {
			info.Class = NumericSafe53
			info.JSType = "number"
		}
	}
	return info
}

// ClassifyTypeNumeric classifies numeric/range/fin types (unwrapping aliases/labels).
func ClassifyTypeNumeric(t spec.Type, typeDefs map[string]spec.TypeDefIR) (NumericInfo, bool) {
	return classifyTypeNumericDepth(t, typeDefs, nil, 0)
}

func classifyTypeNumericDepth(t spec.Type, typeDefs map[string]spec.TypeDefIR, seen map[string]bool, depth int) (NumericInfo, bool) {
	if t == nil || depth > 64 {
		return NumericInfo{}, false
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	switch x := t.(type) {
	case *spec.TQuantity:
		return ClassifyNumericRange(x.Low, x.High, x.Dim), true
	case *spec.TFin:
		info := NumericInfo{Class: NumericU64, JSType: "bigint"}
		if nv, ok := x.N.IsConst(); ok && nv.Sign() >= 0 && nv.IsUint64() {
			n := nv.Uint64()
			info.HasBounds = true
			if n == 0 {
				info.Min, info.Max, info.Class, info.JSType = 1, 0, NumericSafe53, "number"
			} else {
				info.Min, info.Max = 0, n-1
				if info.Max <= MaxSafeJSInt {
					info.Class = NumericSafe53
					info.JSType = "number"
				}
			}
		}
		return info, true
	case *spec.TNominal:
		if td, ok := typeDefs[x.ID.Name]; ok && !td.Opaque && len(td.Params) == 0 && !seen[x.ID.Name] {
			if seen == nil {
				seen = make(map[string]bool)
			}
			seen[x.ID.Name] = true
			defer delete(seen, x.ID.Name)
			return classifyTypeNumericDepth(td.Body, typeDefs, seen, depth+1)
		}
	}
	return NumericInfo{}, false
}

// DefaultLineSpec returns the normative UTF-8 single-line specification for `Line`.
func DefaultLineSpec() LineSpec {
	return LineSpec{
		MinBytes:    1,
		MaxBytes:    1024,
		RequireUTF8: true,
		ForbidBytes: []uint8{0x00, 0x0a, 0x0d},
	}
}

func extractLineSpec(td spec.TypeDefIR) LineSpec {
	ls := DefaultLineSpec()
	body, _ := spec.UnwrapLabel(spec.Deref(td.Body))
	if tb, ok := body.(*spec.TBytes); ok {
		if lo, lok := tb.Low.IsConst(); lok && lo.IsUint64() {
			ls.MinBytes = lo.Uint64()
		}
		if hi, hok := tb.High.IsConst(); hok && hi.IsUint64() {
			ls.MaxBytes = hi.Uint64()
		}
	}
	return ls
}

// BuildCaseSwitchDAG builds a SwitchDAG from an elaborated IRCase node using the
// interval-partitioned Maranget compiler in fari4/bounds.
func BuildCaseSwitchDAG(mod *spec.ModuleIR, cs *spec.IRCase, prof spec.Profile) (*bounds.SwitchDAG, spec.CoverageResult, []*spec.Diag) {
	if cs == nil {
		return &bounds.SwitchDAG{Root: -1}, spec.CoverageResult{Exhaustive: true}, nil
	}
	typeDefs := make(map[string]spec.TypeDefIR)
	choiceDefs := make(map[string]spec.ChoiceDefIR)
	if mod != nil {
		for _, td := range mod.Types {
			typeDefs[td.ID.Name] = td
		}
		for _, cd := range mod.Choices {
			choiceDefs[cd.ID.Name] = cd
		}
	}
	cols := make([]spec.CoverageColumn, len(cs.Scrutinees))
	for i, s := range cs.Scrutinees {
		var ty spec.Type
		if s != nil {
			ty = s.IRType()
		}
		cols[i] = coverageColumnForType(ty, typeDefs, choiceDefs, nil, 0)
	}
	rows := make([]spec.CoverageRow, len(cs.Arms))
	for i, arm := range cs.Arms {
		rows[i] = spec.CoverageRow{
			Index:    i,
			Patterns: arm.Patterns,
			Guarded:  arm.Guard != nil,
			Span:     arm.Span,
		}
	}
	return bounds.CompileSwitchDAG(cols, rows, prof, cs.Span)
}

func coverageColumnForType(t spec.Type, typeDefs map[string]spec.TypeDefIR, choiceDefs map[string]spec.ChoiceDefIR, seen map[string]bool, depth int) spec.CoverageColumn {
	if t == nil || depth > 64 {
		return spec.CoverageColumn{Name: "<unknown>", IsOpen: true}
	}
	in, _ := spec.UnwrapLabel(spec.Deref(t))
	switch x := in.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return spec.CoverageColumn{Name: "Bool", IsBool: true}
		}
		return spec.CoverageColumn{Name: x.String(), IsOpen: true}
	case *spec.TOption:
		return spec.CoverageColumn{
			Name: "Option",
			Variants: []spec.CoverageVariant{
				{Name: "None", Arity: 0},
				{Name: "Some", Arity: 1, SubColumns: []spec.CoverageColumn{coverageColumnForType(x.Elem, typeDefs, choiceDefs, seen, depth+1)}},
			},
		}
	case *spec.TResult:
		return spec.CoverageColumn{
			Name: "Result",
			Variants: []spec.CoverageVariant{
				{Name: "Ok", Arity: 1, SubColumns: []spec.CoverageColumn{coverageColumnForType(x.Ok, typeDefs, choiceDefs, seen, depth+1)}},
				{Name: "Err", Arity: 1, SubColumns: []spec.CoverageColumn{coverageColumnForType(x.Err, typeDefs, choiceDefs, seen, depth+1)}},
			},
		}
	case *spec.TTuple:
		subCols := make([]spec.CoverageColumn, len(x.Elems))
		for i, el := range x.Elems {
			subCols[i] = coverageColumnForType(el, typeDefs, choiceDefs, seen, depth+1)
		}
		return spec.CoverageColumn{
			Name:     "Tuple",
			Variants: []spec.CoverageVariant{{Name: "Tuple", Arity: len(x.Elems), SubColumns: subCols}},
		}
	case *spec.TQuantity:
		lo, lok := x.Low.IsConst()
		hi, hok := x.High.IsConst()
		if lok && hok {
			return spec.CoverageColumn{Name: x.String(), HasRange: true, RangeLow: lo, RangeHigh: hi}
		}
	case *spec.TFin:
		if nv, ok := x.N.IsConst(); ok && nv.Sign() >= 0 {
			return spec.CoverageColumn{
				Name:      x.String(),
				HasRange:  true,
				RangeLow:  big.NewInt(0),
				RangeHigh: new(big.Int).Sub(nv, big.NewInt(1)),
			}
		}
	case *spec.TNominal:
		if td, ok := typeDefs[x.ID.Name]; ok && !td.Opaque && len(td.Params) == 0 && !seen[x.ID.Name] {
			if seen == nil {
				seen = make(map[string]bool)
			}
			seen[x.ID.Name] = true
			defer delete(seen, x.ID.Name)
			return coverageColumnForType(td.Body, typeDefs, choiceDefs, seen, depth+1)
		}
		if ch, ok := choiceDefs[x.ID.Name]; ok && (ch.ID == x.ID || ch.ID.Name == x.ID.Name) {
			if seen[x.ID.Name] {
				return spec.CoverageColumn{Name: x.ID.String(), IsOpen: true}
			}
			if seen == nil {
				seen = make(map[string]bool)
			}
			seen[x.ID.Name] = true
			defer delete(seen, x.ID.Name)
			vars := make([]spec.CoverageVariant, len(ch.Variants))
			for i, v := range ch.Variants {
				impossible := len(v.RetArgs) == len(x.Args) && !planGADTIndicesCompatible(v.RetArgs, x.Args)
				subCols := make([]spec.CoverageColumn, len(v.Fields))
				for j, f := range v.Fields {
					ft := substPlanParams(f.Type, ch.Params, x.Args)
					subCols[j] = coverageColumnForType(ft, typeDefs, choiceDefs, seen, depth+1)
				}
				vars[i] = spec.CoverageVariant{
					Name:       v.Name,
					Arity:      len(v.Fields),
					SubColumns: subCols,
					Impossible: impossible,
				}
			}
			return spec.CoverageColumn{Name: ch.ID.Name, Variants: vars}
		}
	}
	return spec.CoverageColumn{Name: in.String(), IsOpen: true}
}

func planGADTIndicesCompatible(retArgs, scrutArgs []spec.StaticVal) bool {
	for i := range retArgs {
		ra, sa := retArgs[i], scrutArgs[i]
		if ra.Kind.Tag != sa.Kind.Tag {
			continue
		}
		switch ra.Kind.Tag {
		case spec.KindType, spec.KindData:
			rt, st := spec.Deref(ra.Type), spec.Deref(sa.Type)
			if _, ok := rt.(*spec.TVar); ok {
				continue
			}
			if _, ok := st.(*spec.TVar); ok {
				continue
			}
			if !spec.EqualType(rt, st) {
				return false
			}
		case spec.KindNat:
			if rConst, ok1 := ra.Nat.IsConst(); ok1 {
				if sConst, ok2 := sa.Nat.IsConst(); ok2 && rConst.Cmp(sConst) != 0 {
					return false
				}
			}
		}
	}
	return true
}

func substPlanParams(t spec.Type, params []spec.Binder, args []spec.StaticVal) spec.Type {
	if t == nil || len(params) == 0 || len(args) == 0 {
		return t
	}
	typeArgs := make(map[string]spec.Type)
	for i, p := range params {
		if i < len(args) && (p.Kind.Tag == spec.KindType || p.Kind.Tag == spec.KindData) && args[i].Type != nil {
			typeArgs[p.Name] = args[i].Type
		}
	}
	if len(typeArgs) == 0 {
		return t
	}
	return substTypeVars(t, typeArgs, 0)
}

func substTypeVars(t spec.Type, env map[string]spec.Type, depth int) spec.Type {
	if t == nil || depth > 64 {
		return t
	}
	switch x := spec.Deref(t).(type) {
	case *spec.TVar:
		if rep, ok := env[x.Name]; ok {
			return rep
		}
		return x
	case *spec.TLabeled:
		return &spec.TLabeled{Inner: substTypeVars(x.Inner, env, depth+1), Label: x.Label}
	case *spec.TOption:
		return &spec.TOption{Elem: substTypeVars(x.Elem, env, depth+1)}
	case *spec.TResult:
		return &spec.TResult{Ok: substTypeVars(x.Ok, env, depth+1), Err: substTypeVars(x.Err, env, depth+1)}
	case *spec.TSeq:
		return &spec.TSeq{Elem: substTypeVars(x.Elem, env, depth+1), Low: x.Low, High: x.High}
	case *spec.TTuple:
		elems := make([]spec.Type, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = substTypeVars(el, env, depth+1)
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		fields := make([]spec.RowField, len(x.Fields))
		for i, f := range x.Fields {
			fields[i] = spec.RowField{Name: f.Name, Type: substTypeVars(f.Type, env, depth+1)}
		}
		return &spec.TRecord{Fields: fields, Tail: x.Tail, TailID: x.TailID}
	case *spec.TNominal:
		if len(x.Args) == 0 {
			return x
		}
		args := make([]spec.StaticVal, len(x.Args))
		changed := false
		for i, a := range x.Args {
			args[i] = a
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				nt := substTypeVars(a.Type, env, depth+1)
				if nt != a.Type {
					args[i].Type = nt
					changed = true
				}
			case spec.KindRow:
				if a.Row != nil {
					if nr, ok := substTypeVars(a.Row, env, depth+1).(*spec.TRecord); ok && nr != a.Row {
						args[i].Row = nr
						changed = true
					}
				}
			}
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Args = args
		return &cp
	default:
		return x
	}
}

// BuildBackendPlan compiles mod into an immutable, validated multi-target BackendPlan
// sharing one SOURCE_SHA256, canonical PLAN_JSON, FARI_CONTRACT_SHA256, normalized schema,
// Packed1Plan cache, Protocol host roles, and SwitchDAG collection across all backends.
func BuildBackendPlan(mod *spec.ModuleIR, opt PlanOptions) (*BackendPlan, *spec.Diag) {
	target := opt.Target
	if target == "" && mod != nil {
		target = mod.Profile.Target
	}
	if target == "" {
		target = spec.TargetGoLibrary
	}
	if target == spec.TargetGoCustody {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody does not support BackendPlan or table lowering; use EmitGoCustody")
	}
	caps, diag := CheckTargetAdmission(mod, target)
	if diag != nil {
		return nil, diag
	}

	prof := mod.Profile
	if opt.MaxFiniteEnum > 0 {
		prof.MaxFiniteEnum = opt.MaxFiniteEnum
	}
	if prof.MaxFiniteEnum <= 0 {
		prof.MaxFiniteEnum = spec.DefaultMaxFiniteEnum
	}
	if prof.MaxProofStepsAndSplits <= 0 {
		prof.MaxProofStepsAndSplits = spec.DefaultMaxProofStepsAndSplits
	}

	srcDigest := resolvePlanSourceDigest(mod, opt)
	typeDefs := make(map[string]spec.TypeDefIR, len(mod.Types))
	for _, td := range mod.Types {
		typeDefs[td.ID.Name] = td
	}

	lineSpec := DefaultLineSpec()
	if td, ok := typeDefs["Line"]; ok {
		lineSpec = extractLineSpec(td)
	}

	reg := spelling.NewRegistry()
	reg.RegisterModule(mod)
	for _, desc := range mod.CodecDescs {
		reg.RegisterOpaqueCodec(spec.NominalID{Module: mod.Module, Name: desc.TypeName}, desc)
	}

	packedPlans := make(map[string]*spelling.Packed1Plan)
	codecDescs := append([]spec.CodecDescriptor(nil), mod.CodecDescs...)
	seenDesc := make(map[string]bool, len(codecDescs)*2)
	for _, d := range codecDescs {
		seenDesc[d.Family+"|"+d.Version+"|"+d.Carrier+"|"+d.TypeName+"|"+d.Digest] = true
	}
	recordCodec := func(t spec.Type, key string, sp spec.Span) *spelling.Packed1Plan {
		pp, d := reg.CompilePacked1(t, sp)
		if d != nil || pp == nil {
			return nil
		}
		if key != "" {
			packedPlans[key] = clonePacked1Plan(pp)
		}
		for _, carrier := range []string{"bytes", "nibbles"} {
			if desc, d2 := pp.Descriptor(carrier, sp); d2 == nil {
				k := desc.Family + "|" + desc.Version + "|" + desc.Carrier + "|" + desc.TypeName + "|" + desc.Digest
				if !seenDesc[k] {
					seenDesc[k] = true
					codecDescs = append(codecDescs, desc)
				}
			}
		}
		return clonePacked1Plan(pp)
	}

	schema := PlanSchema{Line: &lineSpec, Packed1Plans: packedPlans}

	typesByName := make(map[string]PlanTypeDef, len(mod.Types))
	for _, td := range mod.Types {
		var ls *LineSpec
		if td.ID.Name == "Line" {
			lsCopy := extractLineSpec(td)
			ls = &lsCopy
		}
		pt := PlanTypeDef{
			Name:    td.ID.Name,
			Export:  td.Export,
			Opaque:  td.Opaque,
			Params:  binderNames(td.Params),
			Body:    buildPlanTypeRef(td.Body, typeDefs, lineSpec, nil, 0),
			Line:    ls,
			Derives: sortedTrueKeys(td.Derives),
			Digest:  mod.Interface.TypeDigests[td.ID.Name],
		}
		if len(td.Params) == 0 && (!td.Opaque || td.Derives[spec.PredData]) {
			_ = recordCodec(&spec.TNominal{ID: td.ID, Opaque: td.Opaque, Derives: td.Derives}, td.ID.Name, td.Span)
		}
		schema.Types = append(schema.Types, pt)
		typesByName[pt.Name] = pt
	}
	sort.Slice(schema.Types, func(i, j int) bool { return schema.Types[i].Name < schema.Types[j].Name })

	recordsByName := make(map[string]PlanRecordDef, len(mod.Records))
	for _, rd := range mod.Records {
		var pp *spelling.Packed1Plan
		if len(rd.Params) == 0 && rd.Use == spec.UseReusable {
			pp = recordCodec(&spec.TNominal{ID: rd.ID, Derives: rd.Derives, Use: rd.Use}, rd.ID.Name, rd.Span)
		}
		pr := PlanRecordDef{
			Name:    rd.ID.Name,
			Export:  rd.Export,
			Params:  binderNames(rd.Params),
			Fields:  normalizePlanFields(rd.Fields, typeDefs, lineSpec, true),
			Use:     rd.Use.String(),
			Derives: sortedTrueKeys(rd.Derives),
			Packed1: pp,
			Digest:  mod.Interface.TypeDigests[rd.ID.Name],
		}
		schema.Records = append(schema.Records, pr)
		recordsByName[pr.Name] = pr
	}
	sort.Slice(schema.Records, func(i, j int) bool { return schema.Records[i].Name < schema.Records[j].Name })

	choicesByName := make(map[string]PlanChoiceDef, len(mod.Choices))
	for _, cd := range mod.Choices {
		variants := make([]PlanVariant, len(cd.Variants))
		nullary := len(cd.Variants) > 0 && !cd.IsGADT
		for i, v := range cd.Variants {
			if len(v.Fields) > 0 || len(v.Exist) > 0 {
				nullary = false
			}
			variants[i] = PlanVariant{
				Name:    v.Name,
				Tag:     uint32(i + 1), // strictly 1-based runtime tag
				WireTag: v.Tag,
				Fields:  normalizePlanFields(v.Fields, typeDefs, lineSpec, false),
				IsGADT:  len(v.RetArgs) > 0 || len(v.Exist) > 0,
			}
		}
		var pp *spelling.Packed1Plan
		if len(cd.Params) == 0 && !cd.IsGADT && cd.Use == spec.UseReusable {
			pp = recordCodec(&spec.TNominal{ID: cd.ID, Derives: cd.Derives, Use: cd.Use}, cd.ID.Name, cd.Span)
		}
		pc := PlanChoiceDef{
			Name:      cd.ID.Name,
			Export:    cd.Export,
			Params:    binderNames(cd.Params),
			IsNullary: nullary,
			IsGADT:    cd.IsGADT,
			Use:       cd.Use.String(),
			Variants:  variants,
			Derives:   sortedTrueKeys(cd.Derives),
			Packed1:   pp,
			Digest:    mod.Interface.TypeDigests[cd.ID.Name],
		}
		schema.Choices = append(schema.Choices, pc)
		choicesByName[pc.Name] = pc
	}
	sort.Slice(schema.Choices, func(i, j int) bool { return schema.Choices[i].Name < schema.Choices[j].Name })

	protosByName := make(map[string]PlanProtocolDef, len(mod.Protocols))
	for _, pr := range mod.Protocols {
		pp := buildPlanProtocol(pr)
		schema.Protocols = append(schema.Protocols, pp)
		protosByName[pp.Name] = pp
	}
	sort.Slice(schema.Protocols, func(i, j int) bool { return schema.Protocols[i].Name < schema.Protocols[j].Name })

	sort.Slice(codecDescs, func(i, j int) bool {
		a, b := codecDescs[i], codecDescs[j]
		if a.Family != b.Family {
			return a.Family < b.Family
		}
		if a.TypeName != b.TypeName {
			return a.TypeName < b.TypeName
		}
		if a.Carrier != b.Carrier {
			return a.Carrier < b.Carrier
		}
		return a.Digest < b.Digest
	})
	schema.CodecDescs = codecDescs

	caseDAGs := make(map[*spec.IRCase]*bounds.SwitchDAG)
	refrains := make([]PlanRefrain, 0, len(mod.Refrains))
	for _, ref := range mod.Refrains {
		pr, d := buildPlanRefrain(mod, ref, prof, typeDefs, lineSpec, caseDAGs)
		if d != nil {
			return nil, d
		}
		refrains = append(refrains, pr)
	}

	var topCases []PlanCaseDAG
	for _, expr := range mod.TopLevel {
		if d := collectExprCaseDAGs(mod, "<top-level>", expr, prof, &topCases, caseDAGs); d != nil {
			return nil, d
		}
	}

	contract := PlanContract{
		ABI:           BackendPlanABI,
		Module:        mod.Module,
		SourceSHA256:  srcDigest,
		Schema:        schema,
		Refrains:      refrains,
		TopLevelCases: topCases,
	}
	planJSON, err := marshalCanonicalPlan(contract)
	if err != nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "marshal BackendPlan JSON: %v", err)
	}
	contractSum := sha256.Sum256(planJSON)

	plan := &BackendPlan{
		mod:            mod,
		caps:           caps.Clone(),
		sourceSHA256:   srcDigest,
		planJSON:       planJSON,
		contractSHA256: hex.EncodeToString(contractSum[:]),
		contract:       clonePlanContract(contract),
		caseDAGs:       caseDAGs,
		recordsByName:  recordsByName,
		choicesByName:  choicesByName,
		typesByName:    typesByName,
		protosByName:   protosByName,
	}
	if d := ValidatePlan(plan); d != nil {
		return nil, d
	}
	return plan, nil
}

func resolvePlanSourceDigest(mod *spec.ModuleIR, opt PlanOptions) string {
	if opt.SourceDigest != "" {
		return opt.SourceDigest
	}
	if len(opt.Source) > 0 {
		sum := sha256.Sum256(opt.Source)
		return hex.EncodeToString(sum[:])
	}
	if mod != nil && mod.Interface.SourceDigest != "" {
		return mod.Interface.SourceDigest
	}
	if mod != nil && mod.Source != nil {
		if len(mod.Source.Bytes) > 0 {
			sum := sha256.Sum256(mod.Source.Bytes)
			return hex.EncodeToString(sum[:])
		}
		if mod.Source.SHA256 != "" {
			return mod.Source.SHA256
		}
	}
	modName := ""
	if mod != nil {
		modName = mod.Module
	}
	sum := sha256.Sum256([]byte("module:" + modName))
	return hex.EncodeToString(sum[:])
}

func normalizePlanFields(fields []spec.FieldIR, typeDefs map[string]spec.TypeDefIR, lineSpec LineSpec, sortByFieldID bool) []PlanField {
	if len(fields) == 0 {
		return nil
	}
	out := make([]PlanField, len(fields))
	for i, f := range fields {
		out[i] = PlanField{
			Name:      f.Name,
			FieldID:   f.FieldID,
			DeclIndex: i,
			Type:      buildPlanTypeRef(f.Type, typeDefs, lineSpec, nil, 0),
		}
	}
	if sortByFieldID {
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].FieldID != out[j].FieldID {
				return out[i].FieldID < out[j].FieldID
			}
			return out[i].Name < out[j].Name
		})
	}
	return out
}

func buildPlanTypeRef(t spec.Type, typeDefs map[string]spec.TypeDefIR, lineSpec LineSpec, seen map[string]bool, depth int) PlanTypeRef {
	if t == nil {
		return PlanTypeRef{Repr: "<nil>", Kind: "other"}
	}
	if depth > 64 {
		return PlanTypeRef{Repr: t.String(), Kind: "other"}
	}
	u, _ := spec.UnwrapLabel(spec.Deref(t))
	repr := t.String()
	switch x := u.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return PlanTypeRef{Repr: repr, Kind: "unit"}
		case spec.PrimNever:
			return PlanTypeRef{Repr: repr, Kind: "never"}
		case spec.PrimBool:
			return PlanTypeRef{Repr: repr, Kind: "bool"}
		case spec.PrimToken:
			return PlanTypeRef{Repr: repr, Kind: "token"}
		case spec.PrimGlyph:
			return PlanTypeRef{Repr: repr, Kind: "glyph", Alphabet: x.Alphabet}
		}
	case *spec.TQuantity:
		num := ClassifyNumericRange(x.Low, x.High, x.Dim)
		return PlanTypeRef{Repr: repr, Kind: "quantity", Numeric: &num}
	case *spec.TFin:
		num, _ := ClassifyTypeNumeric(x, nil)
		return PlanTypeRef{Repr: repr, Kind: "fin", Numeric: &num}
	case *spec.TBytes:
		ref := PlanTypeRef{Repr: repr, Kind: "bytes"}
		switch x.Kind {
		case spec.BytesRaw:
			ref.BytesKind = "raw"
		case spec.BytesAscii:
			ref.BytesKind = "ascii"
		case spec.BytesUtf8:
			ref.BytesKind = "utf8"
		}
		if lo, lok := x.Low.IsConst(); lok && lo.IsUint64() {
			if hi, hok := x.High.IsConst(); hok && hi.IsUint64() {
				ref.MinLen, ref.MaxLen, ref.HasLen = lo.Uint64(), hi.Uint64(), true
			}
		}
		return ref
	case *spec.TSeq:
		elem := buildPlanTypeRef(x.Elem, typeDefs, lineSpec, seen, depth+1)
		ref := PlanTypeRef{Repr: repr, Kind: "seq", Elem: &elem}
		if lo, lok := x.Low.IsConst(); lok && lo.IsUint64() {
			if hi, hok := x.High.IsConst(); hok && hi.IsUint64() {
				ref.MinLen, ref.MaxLen, ref.HasLen = lo.Uint64(), hi.Uint64(), true
			}
		}
		return ref
	case *spec.TTuple:
		elems := make([]PlanTypeRef, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = buildPlanTypeRef(el, typeDefs, lineSpec, seen, depth+1)
		}
		return PlanTypeRef{Repr: repr, Kind: "tuple", Elems: elems}
	case *spec.TRecord:
		fields := make([]PlanField, len(x.Fields))
		for i, f := range x.Fields {
			fields[i] = PlanField{Name: f.Name, DeclIndex: i, Type: buildPlanTypeRef(f.Type, typeDefs, lineSpec, seen, depth+1)}
		}
		sort.SliceStable(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
		return PlanTypeRef{Repr: repr, Kind: "struct_record", Fields: fields}
	case *spec.TOption:
		elem := buildPlanTypeRef(x.Elem, typeDefs, lineSpec, seen, depth+1)
		return PlanTypeRef{Repr: repr, Kind: "option", Elem: &elem}
	case *spec.TResult:
		okRef := buildPlanTypeRef(x.Ok, typeDefs, lineSpec, seen, depth+1)
		errRef := buildPlanTypeRef(x.Err, typeDefs, lineSpec, seen, depth+1)
		return PlanTypeRef{Repr: repr, Kind: "result", Ok: &okRef, Err: &errRef}
	case *spec.TNominal:
		if td, ok := typeDefs[x.ID.Name]; ok && !td.Opaque && len(td.Params) == 0 && !seen[x.ID.Name] {
			if seen == nil {
				seen = make(map[string]bool)
			}
			seen[x.ID.Name] = true
			unwrapped := buildPlanTypeRef(td.Body, typeDefs, lineSpec, seen, depth+1)
			delete(seen, x.ID.Name)
			unwrapped.Nominal = x.ID.String()
			return unwrapped
		}
		ref := PlanTypeRef{Repr: repr, Kind: "nominal", Nominal: x.ID.String()}
		if x.ID.Name == "Line" {
			ref.Line = cloneLineSpec(&lineSpec)
		}
		return ref
	case *spec.TVar:
		return PlanTypeRef{Repr: repr, Kind: "var"}
	case *spec.TFn:
		return PlanTypeRef{Repr: repr, Kind: "fn"}
	}
	return PlanTypeRef{Repr: repr, Kind: "other"}
}

func buildPlanProtocol(pr spec.ProtocolDefIR) PlanProtocolDef {
	roles := slices.Clone(pr.Roles)
	terminals := slices.Clone(pr.Terminals)
	sort.Strings(terminals)

	outActs := make(map[string]map[string]bool)
	inActs := make(map[string]map[string]bool)
	initStates := make(map[string]map[string]bool)
	termStates := make(map[string]map[string]bool)
	count := make(map[string]int)
	termSet := make(map[string]bool, len(terminals))
	for _, t := range terminals {
		termSet[t] = true
	}
	addSet := func(m map[string]map[string]bool, role, val string) {
		if role == "" || val == "" {
			return
		}
		if m[role] == nil {
			m[role] = make(map[string]bool)
		}
		m[role][val] = true
	}

	transitions := make([]PlanProtocolTransition, len(pr.Transitions))
	for i, tr := range pr.Transitions {
		transitions[i] = PlanProtocolTransition{
			From: tr.From, To: tr.To, Sender: tr.Sender, Receiver: tr.Receiver,
			Act: tr.Act, Deadline: tr.Deadline, CodecID: tr.CodecID, RefLabel: tr.RefLabel,
		}
		for _, pair := range []struct {
			role string
			acts map[string]map[string]bool
		}{{tr.Sender, outActs}, {tr.Receiver, inActs}} {
			if pair.role != "" {
				addSet(pair.acts, pair.role, tr.Act)
				addSet(initStates, pair.role, tr.From)
				if termSet[tr.To] {
					addSet(termStates, pair.role, tr.To)
				}
				count[pair.role]++
			}
		}
	}

	hostRoles := make([]PlanProtocolRole, len(roles))
	for i, role := range roles {
		hostRoles[i] = PlanProtocolRole{
			Role:           role,
			IsHost:         true,
			OutboundActs:   sortedTrueKeys(outActs[role]),
			InboundActs:    sortedTrueKeys(inActs[role]),
			InitialStates:  sortedTrueKeys(initStates[role]),
			TerminalStates: sortedTrueKeys(termStates[role]),
			ParticipatesIn: count[role],
		}
	}
	return PlanProtocolDef{
		Name: pr.ID.Name, Export: pr.Export, Params: binderNames(pr.Params),
		Roles: roles, HostRoles: hostRoles, Terminals: terminals, Transitions: transitions,
	}
}

func buildPlanRefrain(
	mod *spec.ModuleIR,
	ref spec.RefrainIR,
	prof spec.Profile,
	typeDefs map[string]spec.TypeDefIR,
	lineSpec LineSpec,
	caseDAGs map[*spec.IRCase]*bounds.SwitchDAG,
) (PlanRefrain, *spec.Diag) {
	args := make([]PlanParam, len(ref.Args))
	for i, a := range ref.Args {
		args[i] = PlanParam{Name: a.Name, Type: buildPlanTypeRef(a.Type, typeDefs, lineSpec, nil, 0)}
	}
	effs := make([]string, len(ref.Effects.Items))
	for i, e := range ref.Effects.Items {
		effs[i] = e.String()
	}
	var cases []PlanCaseDAG
	if d := collectExprCaseDAGs(mod, ref.Name, ref.Body, prof, &cases, caseDAGs); d != nil {
		return PlanRefrain{}, d
	}
	return PlanRefrain{
		Name: ref.Name, Export: ref.Export, IsDecision: ref.IsDecision,
		Params: binderNames(ref.Params), Args: args,
		Ret:        buildPlanTypeRef(ref.Ret, typeDefs, lineSpec, nil, 0),
		Effects:    effs,
		EffectTail: ref.Effects.Tail,
		Pure:       ref.Effects.IsPure(),
		Cases:      cases,
	}, nil
}

func collectExprCaseDAGs(
	mod *spec.ModuleIR,
	owner string,
	expr spec.ExprIR,
	prof spec.Profile,
	out *[]PlanCaseDAG,
	caseMap map[*spec.IRCase]*bounds.SwitchDAG,
) *spec.Diag {
	return walkExprIR(expr, func(cur spec.ExprIR) *spec.Diag {
		cs, ok := cur.(*spec.IRCase)
		if !ok {
			return nil
		}
		dag, cov, diags := BuildCaseSwitchDAG(mod, cs, prof)
		for _, d := range diags {
			if d != nil && d.Code != spec.ErrShadow {
				return d
			}
		}
		if dag != nil {
			caseMap[cs] = dag
		}
		scrutNames := make([]string, len(cs.Scrutinees))
		for i, s := range cs.Scrutinees {
			if s != nil && s.IRType() != nil {
				scrutNames[i] = s.IRType().String()
			}
		}
		*out = append(*out, PlanCaseDAG{
			RefrainName: owner,
			CaseIndex:   len(*out),
			Scrutinees:  scrutNames,
			Coverage:    cov,
			DAG:         cloneSwitchDAG(dag),
		})
		return nil
	})
}

// ValidatePlan verifies all structural, admission, hash, schema, and SwitchDAG
// invariants of plan, returning F4-TARGET / F4-CODEC / F4-COVER diagnostics on tamper or drift.
func ValidatePlan(plan *BackendPlan) *spec.Diag {
	if plan == nil || plan.mod == nil {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "cannot validate nil or incomplete BackendPlan")
	}
	if _, d := CheckTargetAdmission(plan.mod, plan.caps.Target); d != nil {
		return d
	}
	if plan.contract.ABI != BackendPlanABI {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "unexpected BackendPlan ABI %q", plan.contract.ABI)
	}
	if !isLowerHexSHA256(plan.sourceSHA256) || plan.contract.SourceSHA256 != plan.sourceSHA256 {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid or mismatched BackendPlan SourceSHA256")
	}
	if len(plan.planJSON) == 0 {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "BackendPlan has empty PlanJSON")
	}
	canonicalBytes, err := marshalCanonicalPlan(plan.contract)
	if err != nil {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "re-marshal BackendPlan contract: %v", err)
	}
	if !bytes.Equal(canonicalBytes, plan.planJSON) {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "BackendPlan PlanJSON does not match canonical contract")
	}
	sum := sha256.Sum256(plan.planJSON)
	if hex.EncodeToString(sum[:]) != plan.contractSHA256 {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "BackendPlan FARIContractSHA256 digest mismatch")
	}
	if d := validateLineSpec(plan.contract.Schema.Line, "schema"); d != nil {
		return d
	}
	for _, td := range plan.contract.Schema.Types {
		if td.Line != nil {
			if d := validateLineSpec(td.Line, td.Name); d != nil {
				return d
			}
		}
		if d := validatePlanTypeRef(td.Body, td.Name); d != nil {
			return d
		}
	}
	for _, rd := range plan.contract.Schema.Records {
		if d := validatePlanRecord(rd, plan.caps); d != nil {
			return d
		}
	}
	for _, cd := range plan.contract.Schema.Choices {
		if d := validatePlanChoice(cd, plan.caps); d != nil {
			return d
		}
	}
	for _, pr := range plan.contract.Schema.Protocols {
		if d := validatePlanProtocol(pr); d != nil {
			return d
		}
	}
	for _, r := range plan.contract.Refrains {
		for _, a := range r.Args {
			if d := validatePlanTypeRef(a.Type, r.Name+"."+a.Name); d != nil {
				return d
			}
		}
		if d := validatePlanTypeRef(r.Ret, r.Name+".ret"); d != nil {
			return d
		}
		for _, c := range r.Cases {
			if d := validateSwitchDAG(c.DAG, r.Name); d != nil {
				return d
			}
		}
	}
	for _, c := range plan.contract.TopLevelCases {
		if d := validateSwitchDAG(c.DAG, "<top-level>"); d != nil {
			return d
		}
	}
	return nil
}

func validateLineSpec(ls *LineSpec, owner string) *spec.Diag {
	if ls == nil {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "missing LineSpec on %s", owner)
	}
	if ls.MinBytes > ls.MaxBytes || !ls.RequireUTF8 {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid LineSpec constraints on %s", owner)
	}
	for _, req := range []uint8{0x00, 0x0a, 0x0d} {
		if !slices.Contains(ls.ForbidBytes, req) {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "LineSpec on %s missing forbidden byte 0x%02x", owner, req)
		}
	}
	return nil
}

func validatePlanTypeRef(ref PlanTypeRef, owner string) *spec.Diag {
	if ref.Line != nil {
		if d := validateLineSpec(ref.Line, owner); d != nil {
			return d
		}
	}
	if ref.Numeric != nil {
		switch ref.Numeric.Class {
		case NumericSafe53:
			if !ref.Numeric.HasBounds || ref.Numeric.Max > MaxSafeJSInt {
				return spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid safe53 numeric classification on %s", owner)
			}
		case NumericU64:
			if ref.Numeric.HasBounds && ref.Numeric.Max <= MaxSafeJSInt {
				return spec.NewDiag(spec.ErrTarget, spec.Span{}, "bounded numeric <= 2^53-1 on %s should classify as safe53", owner)
			}
		default:
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "unknown numeric class %q on %s", ref.Numeric.Class, owner)
		}
	}
	for _, sub := range []*PlanTypeRef{ref.Elem, ref.Ok, ref.Err} {
		if sub != nil {
			if d := validatePlanTypeRef(*sub, owner); d != nil {
				return d
			}
		}
	}
	for _, el := range ref.Elems {
		if d := validatePlanTypeRef(el, owner); d != nil {
			return d
		}
	}
	for _, f := range ref.Fields {
		if d := validatePlanTypeRef(f.Type, owner+"."+f.Name); d != nil {
			return d
		}
	}
	return nil
}

func validatePlanRecord(rd PlanRecordDef, caps TargetCaps) *spec.Diag {
	seenNames := make(map[string]bool, len(rd.Fields))
	seenDecl := make(map[int]bool, len(rd.Fields))
	for i, f := range rd.Fields {
		if caps.IsReservedKey(f.Name) {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "record %s field %q collides with reserved key on %s", rd.Name, f.Name, caps.Target)
		}
		if seenNames[f.Name] {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "duplicate normalized field %q in record %s", f.Name, rd.Name)
		}
		seenNames[f.Name] = true
		if f.DeclIndex < 0 || f.DeclIndex >= len(rd.Fields) || seenDecl[f.DeclIndex] {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid DeclIndex %d in record %s", f.DeclIndex, rd.Name)
		}
		seenDecl[f.DeclIndex] = true
		if i > 0 {
			prev := rd.Fields[i-1]
			if f.FieldID < prev.FieldID || (f.FieldID == prev.FieldID && f.Name <= prev.Name) {
				return spec.NewDiag(spec.ErrCodec, spec.Span{}, "record %s fields are not strictly sorted by FieldID", rd.Name)
			}
		}
		if d := validatePlanTypeRef(f.Type, rd.Name+"."+f.Name); d != nil {
			return d
		}
	}
	return nil
}

func validatePlanChoice(cd PlanChoiceDef, caps TargetCaps) *spec.Diag {
	seenNames := make(map[string]bool, len(cd.Variants))
	seenWire := make(map[uint32]bool, len(cd.Variants))
	for i, v := range cd.Variants {
		if caps.IsReservedKey(v.Name) {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "choice %s variant %q collides with reserved key on %s", cd.Name, v.Name, caps.Target)
		}
		if v.Tag == 0 || v.Tag != uint32(i+1) {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "choice %s variant %q must have normalized 1-based Tag %d, got %d", cd.Name, v.Name, i+1, v.Tag)
		}
		if seenNames[v.Name] {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "duplicate variant %q in choice %s", v.Name, cd.Name)
		}
		seenNames[v.Name] = true
		if seenWire[v.WireTag] {
			return spec.NewDiag(spec.ErrCodec, spec.Span{}, "duplicate wire tag %d in choice %s", v.WireTag, cd.Name)
		}
		seenWire[v.WireTag] = true
		for _, f := range v.Fields {
			if caps.IsReservedKey(f.Name) {
				return spec.NewDiag(spec.ErrTarget, spec.Span{}, "variant %s.%s field %q collides with reserved key on %s", cd.Name, v.Name, f.Name, caps.Target)
			}
			if d := validatePlanTypeRef(f.Type, cd.Name+"."+v.Name+"."+f.Name); d != nil {
				return d
			}
		}
	}
	return nil
}

func validatePlanProtocol(pr PlanProtocolDef) *spec.Diag {
	roleSet := make(map[string]bool, len(pr.Roles))
	for _, r := range pr.Roles {
		roleSet[r] = true
	}
	if len(pr.HostRoles) != len(pr.Roles) {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "protocol %s host role count (%d) != declared roles (%d)", pr.Name, len(pr.HostRoles), len(pr.Roles))
	}
	for _, hr := range pr.HostRoles {
		if !roleSet[hr.Role] {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "protocol %s host role %q absent from Roles", pr.Name, hr.Role)
		}
	}
	for _, tr := range pr.Transitions {
		if tr.From == "" || tr.To == "" || !roleSet[tr.Sender] || !roleSet[tr.Receiver] {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "protocol %s has malformed transition %+v", pr.Name, tr)
		}
	}
	return nil
}

func validateSwitchDAG(dag *bounds.SwitchDAG, owner string) *spec.Diag {
	if dag == nil {
		return spec.NewDiag(spec.ErrCover, spec.Span{}, "nil SwitchDAG in %s", owner)
	}
	n := len(dag.Nodes)
	if n == 0 {
		if dag.Root != -1 {
			return spec.NewDiag(spec.ErrCover, spec.Span{}, "empty SwitchDAG in %s has non-sentinel Root %d", owner, dag.Root)
		}
		return nil
	}
	if dag.Root < 0 || dag.Root >= n {
		return spec.NewDiag(spec.ErrCover, spec.Span{}, "SwitchDAG root %d out of range [0,%d) in %s", dag.Root, n, owner)
	}
	check := func(t int, allowNeg bool) *spec.Diag {
		if (t == -1 && allowNeg) || (t >= 0 && t < n) {
			return nil
		}
		return spec.NewDiag(spec.ErrCover, spec.Span{}, "SwitchDAG target %d out of range [0,%d) in %s", t, n, owner)
	}
	for _, nd := range dag.Nodes {
		var optTargets []int
		var reqTargets []int
		switch nd.Kind {
		case bounds.SwitchNodeLeaf:
			if nd.ArmIndex < -1 {
				return spec.NewDiag(spec.ErrCover, spec.Span{}, "invalid SwitchNodeLeaf ArmIndex %d in %s", nd.ArmIndex, owner)
			}
		case bounds.SwitchNodeGuard:
			optTargets = []int{nd.FailTarget}
		case bounds.SwitchNodeBool:
			reqTargets = []int{nd.FalseTarget, nd.TrueTarget}
		case bounds.SwitchNodeIntRange:
			optTargets = []int{nd.DefaultTarget}
			for _, ic := range nd.IntCases {
				reqTargets = append(reqTargets, ic.Target)
			}
		case bounds.SwitchNodeCtor:
			optTargets = []int{nd.DefaultTarget}
			for _, cc := range nd.CtorCases {
				reqTargets = append(reqTargets, cc.Target)
			}
		case bounds.SwitchNodeStringEq:
			optTargets = []int{nd.DefaultTarget}
			for _, sc := range nd.StringCases {
				reqTargets = append(reqTargets, sc.Target)
			}
		case bounds.SwitchNodeContains:
			reqTargets = []int{nd.MatchTarget, nd.MissTarget}
		}
		for _, t := range optTargets {
			if d := check(t, true); d != nil {
				return d
			}
		}
		for _, t := range reqTargets {
			if d := check(t, false); d != nil {
				return d
			}
		}
	}
	return nil
}

func isLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	ok, err := codegenw5.TryIsLowerHexSha256([]byte(s))
	if err != nil {
		return false
	}
	return ok
}

func marshalCanonicalPlan(contract PlanContract) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(contract); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func binderNames(bs []spec.Binder) []string {
	if len(bs) == 0 {
		return nil
	}
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.Name
	}
	return out
}

func sortedTrueKeys[K ~string](m map[K]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k, ok := range m {
		if ok {
			out = append(out, string(k))
		}
	}
	sort.Strings(out)
	return out
}

func cloneSlice[T any](in []T, fn func(T) T) []T {
	if in == nil {
		return nil
	}
	out := make([]T, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}

func cloneLineSpec(ls *LineSpec) *LineSpec {
	if ls == nil {
		return nil
	}
	cp := *ls
	cp.ForbidBytes = slices.Clone(ls.ForbidBytes)
	return &cp
}

func clonePlanField(f PlanField) PlanField {
	f.Type = clonePlanTypeRef(f.Type)
	return f
}

func clonePlanTypeRef(r PlanTypeRef) PlanTypeRef {
	cp := r
	if r.Numeric != nil {
		nc := *r.Numeric
		cp.Numeric = &nc
	}
	cp.Line = cloneLineSpec(r.Line)
	if r.Elem != nil {
		ec := clonePlanTypeRef(*r.Elem)
		cp.Elem = &ec
	}
	if r.Ok != nil {
		oc := clonePlanTypeRef(*r.Ok)
		cp.Ok = &oc
	}
	if r.Err != nil {
		erc := clonePlanTypeRef(*r.Err)
		cp.Err = &erc
	}
	cp.Elems = cloneSlice(r.Elems, clonePlanTypeRef)
	cp.Fields = cloneSlice(r.Fields, clonePlanField)
	return cp
}

func clonePacked1Field(f spelling.Packed1FieldPlan) spelling.Packed1FieldPlan {
	f.Plan = clonePacked1Plan(f.Plan)
	return f
}

func clonePacked1Variant(v spelling.Packed1VariantPlan) spelling.Packed1VariantPlan {
	v.Fields = cloneSlice(v.Fields, clonePacked1Field)
	return v
}

func clonePacked1Plan(p *spelling.Packed1Plan) *spelling.Packed1Plan {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Elem = clonePacked1Plan(p.Elem)
	cp.Ok = clonePacked1Plan(p.Ok)
	cp.Err = clonePacked1Plan(p.Err)
	cp.Elems = cloneSlice(p.Elems, clonePacked1Plan)
	cp.Fields = cloneSlice(p.Fields, clonePacked1Field)
	cp.FieldOrder = slices.Clone(p.FieldOrder)
	cp.Variants = cloneSlice(p.Variants, clonePacked1Variant)
	cp.TagMap = maps.Clone(p.TagMap)
	cp.Digests = maps.Clone(p.Digests)
	return &cp
}

func cloneSwitchPath(sp bounds.SwitchPath) bounds.SwitchPath {
	sp.Fields = slices.Clone(sp.Fields)
	return sp
}

func cloneSwitchDAG(d *bounds.SwitchDAG) *bounds.SwitchDAG {
	if d == nil {
		return nil
	}
	cp := *d
	cp.Columns = cloneSlice(d.Columns, func(c bounds.SwitchColumn) bounds.SwitchColumn {
		c.Ctors = slices.Clone(c.Ctors)
		return c
	})
	cp.Nodes = cloneSlice(d.Nodes, func(n bounds.SwitchNode) bounds.SwitchNode {
		n.Path = cloneSwitchPath(n.Path)
		n.IntCases = slices.Clone(n.IntCases)
		n.StringCases = slices.Clone(n.StringCases)
		n.CtorCases = cloneSlice(n.CtorCases, func(cc bounds.SwitchCtorCase) bounds.SwitchCtorCase {
			cc.SubCols = cloneSlice(cc.SubCols, cloneSwitchPath)
			return cc
		})
		return n
	})
	cp.ReachableArms = slices.Clone(d.ReachableArms)
	return &cp
}

func clonePlanTypeDef(t PlanTypeDef) PlanTypeDef {
	t.Params = slices.Clone(t.Params)
	t.Body = clonePlanTypeRef(t.Body)
	t.Line = cloneLineSpec(t.Line)
	t.Derives = slices.Clone(t.Derives)
	return t
}

func clonePlanRecordDef(r PlanRecordDef) PlanRecordDef {
	r.Params = slices.Clone(r.Params)
	r.Fields = cloneSlice(r.Fields, clonePlanField)
	r.Derives = slices.Clone(r.Derives)
	r.Packed1 = clonePacked1Plan(r.Packed1)
	return r
}

func clonePlanChoiceDef(c PlanChoiceDef) PlanChoiceDef {
	c.Params = slices.Clone(c.Params)
	c.Variants = cloneSlice(c.Variants, func(v PlanVariant) PlanVariant {
		v.Fields = cloneSlice(v.Fields, clonePlanField)
		return v
	})
	c.Derives = slices.Clone(c.Derives)
	c.Packed1 = clonePacked1Plan(c.Packed1)
	return c
}

func clonePlanProtocolDef(p PlanProtocolDef) PlanProtocolDef {
	p.Params = slices.Clone(p.Params)
	p.Roles = slices.Clone(p.Roles)
	p.Terminals = slices.Clone(p.Terminals)
	p.Transitions = slices.Clone(p.Transitions)
	p.HostRoles = cloneSlice(p.HostRoles, func(hr PlanProtocolRole) PlanProtocolRole {
		hr.OutboundActs = slices.Clone(hr.OutboundActs)
		hr.InboundActs = slices.Clone(hr.InboundActs)
		hr.InitialStates = slices.Clone(hr.InitialStates)
		hr.TerminalStates = slices.Clone(hr.TerminalStates)
		return hr
	})
	return p
}

func clonePlanCaseDAG(c PlanCaseDAG) PlanCaseDAG {
	c.Scrutinees = slices.Clone(c.Scrutinees)
	c.Coverage.Witnesses = slices.Clone(c.Coverage.Witnesses)
	c.Coverage.ShadowedRows = slices.Clone(c.Coverage.ShadowedRows)
	c.DAG = cloneSwitchDAG(c.DAG)
	return c
}

func clonePlanRefrain(r PlanRefrain) PlanRefrain {
	r.Params = slices.Clone(r.Params)
	r.Effects = slices.Clone(r.Effects)
	r.Ret = clonePlanTypeRef(r.Ret)
	r.Args = cloneSlice(r.Args, func(a PlanParam) PlanParam {
		a.Type = clonePlanTypeRef(a.Type)
		return a
	})
	r.Cases = cloneSlice(r.Cases, clonePlanCaseDAG)
	return r
}

func clonePlanSchema(s PlanSchema) PlanSchema {
	s.Line = cloneLineSpec(s.Line)
	s.Types = cloneSlice(s.Types, clonePlanTypeDef)
	s.Records = cloneSlice(s.Records, clonePlanRecordDef)
	s.Choices = cloneSlice(s.Choices, clonePlanChoiceDef)
	s.Protocols = cloneSlice(s.Protocols, clonePlanProtocolDef)
	s.CodecDescs = cloneSlice(s.CodecDescs, func(d spec.CodecDescriptor) spec.CodecDescriptor {
		d.FieldOrder = slices.Clone(d.FieldOrder)
		d.Tags = maps.Clone(d.Tags)
		return d
	})
	if s.Packed1Plans != nil {
		cp := make(map[string]*spelling.Packed1Plan, len(s.Packed1Plans))
		for k, v := range s.Packed1Plans {
			cp[k] = clonePacked1Plan(v)
		}
		s.Packed1Plans = cp
	}
	return s
}

func clonePlanContract(c PlanContract) PlanContract {
	c.Schema = clonePlanSchema(c.Schema)
	c.Refrains = cloneSlice(c.Refrains, clonePlanRefrain)
	c.TopLevelCases = cloneSlice(c.TopLevelCases, clonePlanCaseDAG)
	return c
}
