package ir

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/million8cat"
)

// VerifyResult contains the deterministic outcome, digests, explain report, and diagnostics of Verify.
type VerifyResult struct {
	Valid                 bool           `json:"valid"`
	SourceDigest          string         `json:"source_digest"`
	CanonicalSourceDigest string         `json:"canonical_source_digest"`
	InterfaceDigest       string         `json:"interface_digest"`
	PlanDigest            string         `json:"plan_digest"`
	Explain               *ExplainReport `json:"explain,omitempty"`
	Diagnostics           DiagList       `json:"diagnostics,omitempty"`
}

const maxVerifyDepth = 512

type verifyState struct {
	prog         *Program
	diags        DiagList
	loops        []BoundedLoopInfo
	ownership    []OwnershipEvent
	checkpoints  []CheckpointExplain
	coverage     []CoverageSummary
	maxSteps     uint64
	maxCollCap   uint64
	closures     int
	usesFloat64  bool
	usesMillion8 bool
	typeNodes    int
	callGraph    map[string][]string
	nextBindID   uint64
	typeDepth    int
	exprDepth    int
	stmtDepth    int
	patDepth     int
	vnodeDepth   int
	activeTypes  map[*Type]bool
	activeExprs  map[*Expr]bool
	activeStmts  map[*Stmt]bool
	activePats   map[*Pattern]bool
	activeVNodes map[*VNodeSpec]bool
}

func (vs *verifyState) allocBindID() uint64 {
	vs.nextBindID++
	return vs.nextBindID
}

func (vs *verifyState) addDiag(d *Diag) {
	if d != nil {
		vs.diags.Add(d)
	}
}

func (vs *verifyState) trackSteps(n uint64) {
	if n > vs.maxSteps {
		vs.maxSteps = n
	}
}

func (vs *verifyState) trackCollCap(n uint64) {
	if n > vs.maxCollCap {
		vs.maxCollCap = n
	}
}

// Verify independently checks prog without inference: bounds, types, effect rows,
// ownership discipline, serializable checkpoints, match coverage, and P2-P7 invariants.
// Returns deterministic digests, ExplainReport, and causally sorted diagnostics.
func Verify(prog *Program) (*VerifyResult, DiagList) {
	res := &VerifyResult{}
	if prog == nil {
		d := NewDiag(ErrSyntax, Span{}, "program is nil")
		res.Diagnostics = DiagList{d}
		return res, res.Diagnostics
	}

	vs := &verifyState{
		prog:         prog,
		callGraph:    make(map[string][]string),
		activeTypes:  make(map[*Type]bool),
		activeExprs:  make(map[*Expr]bool),
		activeStmts:  make(map[*Stmt]bool),
		activePats:   make(map[*Pattern]bool),
		activeVNodes: make(map[*VNodeSpec]bool),
	}

	if prog.ABI != ABI && prog.ABI != ABI2 {
		vs.addDiag(NewDiag(ErrSyntax, Span{}, "unsupported ABI %q; expected %q or %q", prog.ABI, ABI, ABI2))
	}
	if prog.Edition != "" && prog.Edition != Edition {
		vs.addDiag(NewDiag(ErrSyntax, Span{}, "unsupported edition %q; expected %q", prog.Edition, Edition))
	}
	if prog.Module == "" {
		vs.addDiag(NewDiag(ErrSyntax, Span{}, "module name must not be empty"))
	}
	if prog.Profile.MaxLoopSteps == 0 {
		vs.addDiag(NewDiag(ErrLimit, Span{}, "profile max_loop_steps must be > 0"))
	}
	if prog.Profile.MaxTypeNodes == 0 {
		vs.addDiag(NewDiag(ErrLimit, Span{}, "profile max_type_nodes must be > 0"))
	}

	vs.verifyTypes()
	vs.verifyEffects()
	vs.verifyFunctions()
	vs.verifyCallGraphCycles()
	vs.verifyStateMachine()
	vs.verifyActorsAndSupervisors()
	vs.verifyAppSpecs()

	sorted := vs.diags.Sort()
	res.Diagnostics = sorted
	res.Valid = !sorted.HasErrors()
	res.SourceDigest = ComputeSourceDigest(prog)
	res.CanonicalSourceDigest = ComputeCanonicalSourceDigest(prog)
	res.InterfaceDigest = ComputeInterfaceDigest(prog)
	res.PlanDigest = ComputePlanDigest(prog)
	res.Explain = buildExplainReport(prog, vs)
	return res, res.Diagnostics
}

func (vs *verifyState) verifyTypes() {
	seenNames := make(map[string]Span, len(vs.prog.Types))
	for _, td := range vs.prog.Types {
		if td.Name == "" {
			vs.addDiag(NewDiag(ErrKind, td.Span, "type declaration must have a name"))
			continue
		}
		if prev, dup := seenNames[td.Name]; dup {
			vs.addDiag(NewDiag(ErrKind, td.Span, "duplicate type declaration %q", td.Name).WithRelated(prev, "previously declared here"))
			continue
		}
		seenNames[td.Name] = td.Span
		if td.Body == nil {
			if !td.Opaque {
				vs.addDiag(NewDiag(ErrKind, td.Span, "non-opaque type %q must define a body", td.Name))
			}
			continue
		}
		vs.checkType(td.Body, td.Span, td.Name, map[string]bool{td.Name: true})
	}
}

func (vs *verifyState) checkType(t *Type, sp Span, owner string, visiting map[string]bool) {
	if t == nil {
		vs.addDiag(NewDiag(ErrType, sp, "missing type in %s", owner))
		return
	}
	if !t.Span.IsZero() {
		sp = t.Span
	}
	if vs.typeDepth >= maxVerifyDepth {
		vs.addDiag(NewDiag(ErrLimit, sp, "type nesting depth exceeds limit %d in %s", maxVerifyDepth, owner))
		return
	}
	if vs.activeTypes[t] {
		vs.addDiag(NewDiag(ErrRecur, sp, "cyclic type pointer reference in %s", owner))
		return
	}
	vs.activeTypes[t] = true
	vs.typeDepth++
	defer func() {
		vs.typeDepth--
		delete(vs.activeTypes, t)
	}()
	vs.typeNodes++
	if vs.prog.Profile.MaxTypeNodes > 0 && vs.typeNodes > vs.prog.Profile.MaxTypeNodes {
		vs.addDiag(NewDiag(ErrLimit, sp, "type node count exceeds profile limit %d", vs.prog.Profile.MaxTypeNodes))
		return
	}

	switch t.Kind {
	case TypeUnit, TypeNever, TypeBool,
		TypeInt8, TypeInt16, TypeInt32, TypeInt64,
		TypeUInt8, TypeUInt16, TypeUInt32, TypeUInt64:
		return
	case TypeFixed:
		if t.Scale > DefaultMaxFixedScale {
			vs.addDiag(NewDiag(ErrBound, sp, "Fixed scale %d exceeds maximum %d", t.Scale, DefaultMaxFixedScale))
		}
		if t.Precision > 0 && t.Scale > t.Precision {
			vs.addDiag(NewDiag(ErrBound, sp, "Fixed scale %d exceeds precision %d", t.Scale, t.Precision))
		}
		if t.Rounding != "" && !t.Rounding.Valid() {
			vs.addDiag(NewDiag(ErrType, sp, "invalid Fixed rounding mode %q", t.Rounding))
		}
	case TypeFloat64:
		vs.usesFloat64 = true
		if !vs.prog.Profile.AllowFloat64 {
			vs.addDiag(NewDiag(ErrFloat, sp, "Float64 in %s requires opt-in float64 profile", owner).WithHint("enable Profile.AllowFloat64 with explicit NaN/Inf/Rounding policy"))
			return
		}
		if t.Float == nil {
			vs.addDiag(NewDiag(ErrFloat, sp, "Float64 in %s requires explicit Float64Policy (NaN, Inf, Rounding)", owner))
			return
		}
		if !isValidNaNPolicy(t.Float.NaN) || !isValidInfPolicy(t.Float.Inf) || !t.Float.Rounding.Valid() {
			vs.addDiag(NewDiag(ErrFloat, sp, "invalid or incomplete Float64Policy in %s", owner))
		}
	case TypeTimestamp, TypeDuration:
		if !t.Unit.Valid() {
			vs.addDiag(NewDiag(ErrUnit, sp, "%s in %s requires explicit valid TimeUnit (ns|us|ms|s), got %q", t.Kind, owner, t.Unit))
		}
	case TypeUtf8, TypeBytes:
		if t.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, sp, "%s in %s must specify positive Max bound", t.Kind, owner))
		}
		if t.Min > t.Max {
			vs.addDiag(NewDiag(ErrBound, sp, "%s in %s has Min (%d) > Max (%d)", t.Kind, owner, t.Min, t.Max))
		}
		if vs.prog.Profile.MaxAllocBytes > 0 && t.Max > vs.prog.Profile.MaxAllocBytes {
			vs.addDiag(NewDiag(ErrLimit, sp, "%s max (%d) in %s exceeds profile MaxAllocBytes (%d)", t.Kind, t.Max, owner, vs.prog.Profile.MaxAllocBytes))
		}
		vs.trackCollCap(t.Max)
	case TypeSeq:
		if t.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, sp, "Seq in %s must specify positive Max bound", owner))
		}
		if t.Min > t.Max {
			vs.addDiag(NewDiag(ErrBound, sp, "Seq in %s has Min (%d) > Max (%d)", owner, t.Min, t.Max))
		}
		if vs.prog.Profile.MaxAllocBytes > 0 && t.Max > vs.prog.Profile.MaxAllocBytes {
			vs.addDiag(NewDiag(ErrLimit, sp, "Seq max (%d) in %s exceeds profile MaxAllocBytes (%d)", t.Max, owner, vs.prog.Profile.MaxAllocBytes))
		}
		vs.trackCollCap(t.Max)
		vs.checkType(t.Elem, sp, owner+".elem", visiting)
	case TypeSet, TypeQueue, TypeChannel:
		if t.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, sp, "%s in %s must specify positive Max capacity", t.Kind, owner))
		}
		if vs.prog.Profile.MaxAllocBytes > 0 && t.Max > vs.prog.Profile.MaxAllocBytes {
			vs.addDiag(NewDiag(ErrLimit, sp, "%s max (%d) in %s exceeds profile MaxAllocBytes (%d)", t.Kind, t.Max, owner, vs.prog.Profile.MaxAllocBytes))
		}
		vs.trackCollCap(t.Max)
		vs.checkType(t.Elem, sp, owner+".elem", visiting)
		if t.Kind == TypeSet && !IsOrderedKey(vs.prog, t.Elem) {
			vs.addDiag(NewDiag(ErrType, sp, "Set element type %s in %s must support deterministic ordering", t.Elem, owner))
		}
	case TypeArena:
		if t.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, sp, "Arena in %s must specify positive Max capacity", owner))
		}
		if vs.prog.Profile.MaxAllocBytes > 0 && t.Max > vs.prog.Profile.MaxAllocBytes {
			vs.addDiag(NewDiag(ErrLimit, sp, "Arena max (%d) in %s exceeds profile MaxAllocBytes (%d)", t.Max, owner, vs.prog.Profile.MaxAllocBytes))
		}
		vs.trackCollCap(t.Max)
		// Arena breaks direct value recursion by storing nodes in a bounded slot table.
		vs.checkType(t.Elem, sp, owner+".arena_elem", map[string]bool{})
	case TypeRef:
		// Ref<T> is a bounded index handle into an Arena, breaking non-arena recursion cycles.
		if t.Name == "" && t.Elem == nil {
			vs.addDiag(NewDiag(ErrType, sp, "Ref in %s must specify target arena name or element type", owner))
		}
		if t.Elem != nil {
			if t.Elem.Kind == TypeNamed {
				if vs.prog.LookupType(t.Elem.Name) == nil {
					vs.addDiag(NewDiag(ErrType, sp, "Ref in %s references unresolved named type %q", owner, t.Elem.Name))
				}
			} else if !visiting[t.Name] {
				vs.checkType(t.Elem, sp, owner+".ref_elem", map[string]bool{})
			}
		}
	case TypeMap:
		if t.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, sp, "Map in %s must specify positive Max capacity", owner))
		}
		if vs.prog.Profile.MaxAllocBytes > 0 && t.Max > vs.prog.Profile.MaxAllocBytes {
			vs.addDiag(NewDiag(ErrLimit, sp, "Map max (%d) in %s exceeds profile MaxAllocBytes (%d)", t.Max, owner, vs.prog.Profile.MaxAllocBytes))
		}
		vs.trackCollCap(t.Max)
		vs.checkType(t.Key, sp, owner+".key", visiting)
		vs.checkType(t.Elem, sp, owner+".val", visiting)
		if !IsOrderedKey(vs.prog, t.Key) {
			vs.addDiag(NewDiag(ErrType, sp, "Map key type %s in %s must support deterministic ordering", t.Key, owner))
		}
	case TypePQueue:
		if t.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, sp, "PQueue in %s must specify positive Max capacity", owner))
		}
		if vs.prog.Profile.MaxAllocBytes > 0 && t.Max > vs.prog.Profile.MaxAllocBytes {
			vs.addDiag(NewDiag(ErrLimit, sp, "PQueue max (%d) in %s exceeds profile MaxAllocBytes (%d)", t.Max, owner, vs.prog.Profile.MaxAllocBytes))
		}
		if t.Order != "" && !isValidSortOrder(t.Order) {
			vs.addDiag(NewDiag(ErrKind, sp, "PQueue in %s has invalid SortOrder %q", owner, t.Order))
		}
		vs.trackCollCap(t.Max)
		vs.checkType(t.Elem, sp, owner+".elem", visiting)
		if t.Priority != nil {
			vs.checkType(t.Priority, sp, owner+".priority", visiting)
			if !IsOrderedKey(vs.prog, t.Priority) {
				vs.addDiag(NewDiag(ErrType, sp, "PQueue priority type %s in %s must support deterministic ordering", t.Priority, owner))
			}
		} else if !IsOrderedKey(vs.prog, t.Elem) {
			vs.addDiag(NewDiag(ErrType, sp, "PQueue element type %s in %s requires explicit Priority type or ordering", t.Elem, owner))
		}
	case TypeOption, TypeJsonPresence, TypeTicket, TypeContinuation:
		vs.checkType(t.Elem, sp, owner+".elem", visiting)
	case TypeResult:
		vs.checkType(t.Elem, sp, owner+".ok", visiting)
		vs.checkType(t.Err, sp, owner+".err", visiting)
	case TypeJsonValue:
		if t.MaxDepth == 0 || t.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, sp, "JsonValue in %s must specify positive MaxDepth and Max nodes", owner))
		}
	case TypeTuple:
		for i, e := range t.Elems {
			vs.checkType(e, sp, fmt.Sprintf("%s.%d", owner, i), visiting)
		}
	case TypeRecord:
		seen := make(map[string]bool, len(t.Fields))
		for _, f := range t.Fields {
			if f.Name == "" || seen[f.Name] {
				vs.addDiag(NewDiag(ErrKind, f.Span, "invalid or duplicate record field %q in %s", f.Name, owner))
			}
			seen[f.Name] = true
			vs.checkType(f.Type, f.Span, owner+"."+f.Name, visiting)
		}
	case TypeChoice:
		seenNames := make(map[string]bool, len(t.Variants))
		seenTags := make(map[uint32]bool, len(t.Variants))
		if len(t.Variants) == 0 {
			vs.addDiag(NewDiag(ErrKind, sp, "Choice %s must declare at least one variant", owner))
		}
		for _, v := range t.Variants {
			if v.Name == "" || seenNames[v.Name] {
				vs.addDiag(NewDiag(ErrKind, v.Span, "invalid or duplicate choice variant %q in %s", v.Name, owner))
			}
			if v.Tag == 0 || seenTags[v.Tag] {
				vs.addDiag(NewDiag(ErrKind, v.Span, "choice variant %s.%s requires unique non-zero 1-based tag (got %d)", owner, v.Name, v.Tag))
			}
			seenNames[v.Name] = true
			seenTags[v.Tag] = true
			fNames := make(map[string]bool, len(v.Fields))
			for _, f := range v.Fields {
				if f.Name == "" || fNames[f.Name] {
					vs.addDiag(NewDiag(ErrKind, f.Span, "invalid or duplicate field %q in %s.%s", f.Name, owner, v.Name))
				}
				fNames[f.Name] = true
				vs.checkType(f.Type, f.Span, owner+"."+v.Name+"."+f.Name, visiting)
			}
		}
	case TypeClosure:
		for _, eff := range t.Effects {
			if eff == "" || (!isValidEffectKind(EffectKind(eff)) && vs.prog.LookupEffect(eff) == nil) {
				vs.addDiag(NewDiag(ErrEffect, sp, "closure type in %s declares unknown effect %q", owner, eff))
			}
		}
		for i, p := range t.Params {
			vs.checkType(p, sp, fmt.Sprintf("%s.param%d", owner, i), visiting)
		}
		vs.checkType(t.Return, sp, owner+".return", visiting)
		seenTags := make(map[string]bool, len(t.ClosureVariants))
		for _, cv := range t.ClosureVariants {
			if cv.Tag == "" || seenTags[cv.Tag] {
				vs.addDiag(NewDiag(ErrKind, cv.Span, "invalid or duplicate closure variant tag %q in %s", cv.Tag, owner))
			}
			seenTags[cv.Tag] = true
			for _, f := range cv.EnvFields {
				if f.Type != nil && vs.containsHostHandle(f.Type) {
					vs.addDiag(NewDiag(ErrEscape, f.Span, "defunctionalized closure variant %s cannot capture host handle %q", cv.Tag, f.Name))
				}
				if !t.Once && f.Type != nil && vs.typeDiscipline(f.Type) != UseReusable {
					vs.addDiag(NewDiag(ErrUse, f.Span, "reusable closure variant %s cannot capture %s value %q", cv.Tag, vs.typeDiscipline(f.Type), f.Name))
				}
				vs.checkType(f.Type, f.Span, owner+".env."+f.Name, visiting)
			}
		}
	case TypeNamed:
		if visiting[t.Name] {
			vs.addDiag(NewDiag(ErrRecur, sp, "unbounded recursive type %q must use Arena<Node,Max> and Ref<Node>", t.Name))
			return
		}
		td := vs.prog.LookupType(t.Name)
		if td == nil {
			vs.addDiag(NewDiag(ErrType, sp, "unresolved named type %q in %s", t.Name, owner))
			return
		}
		if len(td.Params) != len(t.Elems) {
			vs.addDiag(NewDiag(ErrType, sp, "named type %q expects %d type arguments, got %d", t.Name, len(td.Params), len(t.Elems)))
		}
		if td.Body != nil {
			next := make(map[string]bool, len(visiting)+1)
			for k, v := range visiting {
				next[k] = v
			}
			next[t.Name] = true
			vs.checkType(td.Body, sp, t.Name, next)
		}
		for _, a := range t.Elems {
			vs.checkType(a, sp, owner+".arg", visiting)
		}
	case TypeActorRef:
		vs.checkType(t.Msg, sp, owner+".msg", visiting)
		vs.checkType(t.Reply, sp, owner+".reply", visiting)
	case TypeVar, TypeHostHandle:
		return
	case TypeMillionID, TypeBandBin, TypeLevelCode:
		vs.usesMillion8 = true
		return
	case TypeMillion8:
		vs.usesMillion8 = true
		if t.Name == "" {
			vs.addDiag(NewDiag(ErrType, sp, "Million8 in %s requires explicit schema ID", owner))
			return
		}
		if _, ok := million8cat.LookupSchema(t.Name); !ok {
			vs.addDiag(NewDiag(ErrType, sp, "unknown Million8 schema %q in %s", t.Name, owner))
		}
		return
	default:
		vs.addDiag(NewDiag(ErrKind, sp, "unknown type kind %q in %s", t.Kind, owner))
	}
}

type varBinding struct {
	id        uint64
	typ       *Type
	use       UseDiscipline
	mutable   bool
	consumed  bool
	span      Span
	loopDepth int
}

type repeatFrame struct {
	label        string
	loopDepth    int
	expectedType *Type
	inits        []LetBinding
	breakTypes   []*Type
	breakSpans   []Span
}

type checkCtx struct {
	fn                    *FuncDecl
	vars                  map[string]*varBinding
	consumedIDs           map[uint64]bool
	loopDepth             int
	foldDepth             int
	guardMaxID            uint64
	inConcurrent          bool
	concurrentScopeMaxID  uint64
	concurrentAssignMaxID uint64
	concurrentOp          string
	diverged              bool
	inFold                bool
	foldAccType           *Type
	inRepeat              bool
	currentLoop           *repeatFrame
	labels                map[string]bool
	labelFrames           map[string]*repeatFrame
}

func sortedVarNames(vars map[string]*varBinding) []string {
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (vs *verifyState) checkUnconsumedLinearFromDepth(ctx *checkCtx, minLoopDepth int, sp Span, exitDesc string) {
	if ctx == nil || ctx.diverged {
		return
	}
	for _, name := range sortedVarNames(ctx.vars) {
		b := ctx.vars[name]
		if b.use != UseLinear || b.consumed || b.loopDepth < minLoopDepth {
			continue
		}
		vs.addDiag(NewDiag(ErrUse, sp, "linear value %q is not consumed before %s", name, exitDesc).
			WithRelated(b.span, "bound here"))
	}
}

func (c *checkCtx) recordShadowedConsumed(prev *varBinding) {
	if c == nil || prev == nil || !prev.consumed || (prev.use != UseLinear && prev.use != UseAffine) {
		return
	}
	if c.consumedIDs == nil {
		c.consumedIDs = make(map[uint64]bool)
	}
	c.consumedIDs[prev.id] = true
}

func (c *checkCtx) isBindingConsumed(name string, pb *varBinding) bool {
	if c == nil || pb == nil {
		return false
	}
	if c.consumedIDs != nil && c.consumedIDs[pb.id] {
		return true
	}
	b, ok := c.vars[name]
	return ok && b.id == pb.id && b.consumed
}

func (c *checkCtx) propagateConsumptionFrom(child *checkCtx) {
	if c == nil || child == nil {
		return
	}
	for name, orig := range c.vars {
		if b, ok := child.vars[name]; ok && b.id == orig.id {
			orig.consumed = b.consumed
		} else if child.isBindingConsumed(name, orig) {
			orig.consumed = true
		}
	}
}

func (c *checkCtx) isConcurrentOuter(b *varBinding) bool {
	return c != nil && c.inConcurrent && b != nil && b.id <= c.concurrentScopeMaxID
}

func (c *checkCtx) isMultiBranchConcurrentOuter(b *varBinding) bool {
	return c != nil && c.concurrentAssignMaxID > 0 && b != nil && b.id <= c.concurrentAssignMaxID
}

func (c *checkCtx) scopeName() string {
	if c != nil && c.fn != nil && c.fn.Name != "" {
		return c.fn.Name
	}
	return "<expr>"
}

func (c *checkCtx) clone() *checkCtx {
	cp := &checkCtx{
		fn:                    c.fn,
		vars:                  make(map[string]*varBinding, len(c.vars)),
		loopDepth:             c.loopDepth,
		foldDepth:             c.foldDepth,
		guardMaxID:            c.guardMaxID,
		inConcurrent:          c.inConcurrent,
		concurrentScopeMaxID:  c.concurrentScopeMaxID,
		concurrentAssignMaxID: c.concurrentAssignMaxID,
		concurrentOp:          c.concurrentOp,
		diverged:              c.diverged,
		inFold:                c.inFold,
		foldAccType:           c.foldAccType,
		inRepeat:              c.inRepeat,
		currentLoop:           c.currentLoop,
		labels:                make(map[string]bool, len(c.labels)),
		labelFrames:           make(map[string]*repeatFrame, len(c.labelFrames)),
	}
	if len(c.consumedIDs) > 0 {
		cp.consumedIDs = make(map[uint64]bool, len(c.consumedIDs))
		for k, v := range c.consumedIDs {
			cp.consumedIDs[k] = v
		}
	}
	for k, v := range c.vars {
		vc := *v
		cp.vars[k] = &vc
	}
	for k, v := range c.labels {
		cp.labels[k] = v
	}
	for k, v := range c.labelFrames {
		cp.labelFrames[k] = v
	}
	return cp
}

func (vs *verifyState) verifyFunctions() {
	seen := make(map[string]Span, len(vs.prog.Functions))
	for i := range vs.prog.Functions {
		fn := &vs.prog.Functions[i]
		if fn.Name == "" {
			vs.addDiag(NewDiag(ErrSyntax, fn.Span, "function declaration must have a name"))
			continue
		}
		if prev, dup := seen[fn.Name]; dup {
			vs.addDiag(NewDiag(ErrKind, fn.Span, "duplicate function declaration %q", fn.Name).WithRelated(prev, "previously declared here"))
			continue
		}
		seen[fn.Name] = fn.Span
		if fn.MaxWork > vs.prog.Profile.MaxLoopSteps {
			vs.addDiag(NewDiag(ErrBudget, fn.Span, "function %s max_work (%d) exceeds profile ceiling (%d)", fn.Name, fn.MaxWork, vs.prog.Profile.MaxLoopSteps))
		}
		vs.trackSteps(fn.MaxWork)
		seenParams := make(map[string]bool, len(fn.Params))
		for _, p := range fn.Params {
			if p.Name == "" || seenParams[p.Name] {
				vs.addDiag(NewDiag(ErrKind, p.Span, "invalid or duplicate parameter %q in function %s", p.Name, fn.Name))
			}
			seenParams[p.Name] = true
			vs.checkType(p.Type, p.Span, fn.Name+"."+p.Name, map[string]bool{})
		}
		vs.checkType(fn.Return, fn.Span, fn.Name+".return", map[string]bool{})
		for _, eff := range fn.Effects {
			if !isValidEffectKind(EffectKind(eff)) && vs.prog.LookupEffect(eff) == nil {
				vs.addDiag(NewDiag(ErrEffect, fn.Span, "function %s declares unknown effect %q", fn.Name, eff))
			}
		}

		if fn.Body == nil {
			continue
		}
		ctx := &checkCtx{
			fn:          fn,
			vars:        make(map[string]*varBinding, len(fn.Params)),
			labels:      make(map[string]bool),
			labelFrames: make(map[string]*repeatFrame),
		}
		for _, p := range fn.Params {
			u := vs.typeDiscipline(p.Type)
			ctx.vars[p.Name] = &varBinding{id: vs.allocBindID(), typ: p.Type, use: u, span: p.Span}
			vs.ownership = append(vs.ownership, OwnershipEvent{
				Scope: fn.Name, Action: "bind", Name: p.Name, Type: p.Type.String(), Use: u, Span: p.Span,
			})
		}
		retType := vs.checkExpr(ctx, fn.Body)
		if retType != nil && fn.Return != nil && !vs.exprFitsType(fn.Body, retType, fn.Return) {
			vs.addDiag(NewDiag(ErrType, fn.Body.Span, "function %s body type mismatch", fn.Name).
				WithExpectedInferred(fn.Return.String(), retType.String()))
		}
		if !ctx.diverged {
			for _, name := range sortedVarNames(ctx.vars) {
				b := ctx.vars[name]
				if b.use == UseLinear && !b.consumed {
					vs.addDiag(NewDiag(ErrUse, b.span, "linear value %q in function %s is never consumed", name, fn.Name))
				}
			}
		}
	}
}

func (vs *verifyState) resolveType(t *Type) *Type {
	if t == nil || t.Kind != TypeNamed {
		return t
	}
	seen := map[string]bool{}
	seenPtrs := map[*Type]bool{}
	for steps := 0; t != nil && t.Kind == TypeNamed && steps < maxVerifyDepth; steps++ {
		if seenPtrs[t] || (t.Name != "" && seen[t.Name]) {
			break
		}
		seenPtrs[t] = true
		if t.Name != "" {
			seen[t.Name] = true
		}
		td := vs.prog.LookupType(t.Name)
		if td == nil || td.Body == nil || td.Opaque {
			break
		}
		t = td.Body
	}
	return t
}

func (vs *verifyState) typesMatch(a, b *Type) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.Kind == TypeNever || b.Kind == TypeNever {
		return true
	}
	ra := vs.resolveType(a)
	rb := vs.resolveType(b)
	if EqualType(ra, rb) {
		return true
	}
	// Structural nominal aliases match by name if opaque.
	if a.Kind == TypeNamed && b.Kind == TypeNamed && a.Name == b.Name {
		return true
	}
	return false
}

func (vs *verifyState) matchesTypeName(t *Type, expectedName string) bool {
	if t == nil || expectedName == "" {
		return true
	}
	if t.Name != "" {
		return t.Name == expectedName
	}
	seen := map[string]bool{}
	seenPtrs := map[*Type]bool{}
	sawNamed := false
	cur := t
	for steps := 0; cur != nil && steps < maxVerifyDepth; steps++ {
		if seenPtrs[cur] {
			break
		}
		seenPtrs[cur] = true
		if cur.Kind == TypeNamed {
			sawNamed = true
			if cur.Name == expectedName {
				return true
			}
			if cur.Name == "" || seen[cur.Name] {
				break
			}
			seen[cur.Name] = true
			td := vs.prog.LookupType(cur.Name)
			if td == nil || td.Body == nil || td.Opaque {
				break
			}
			cur = td.Body
			continue
		}
		if cur.Name != "" {
			return cur.Name == expectedName
		}
		return !sawNamed
	}
	return false
}

func (vs *verifyState) typeDiscipline(t *Type) UseDiscipline {
	return vs.typeDisciplineVisited(t, map[string]bool{}, nil, 0)
}

func (vs *verifyState) typeDisciplineVisited(t *Type, seen map[string]bool, seenPtrs map[*Type]bool, depth int) UseDiscipline {
	if t == nil || depth > maxVerifyDepth {
		return UseReusable
	}
	if seenPtrs != nil && seenPtrs[t] {
		return UseReusable
	}
	if t.Use != "" {
		return t.Use
	}
	switch t.Kind {
	case TypeTicket, TypeHostHandle:
		return UseLinear
	case TypeClosure:
		if t.Once {
			return UseLinear
		}
		return UseReusable
	}
	if seenPtrs == nil {
		seenPtrs = make(map[*Type]bool)
	}
	seenPtrs[t] = true
	defer delete(seenPtrs, t)
	switch t.Kind {
	case TypeNamed:
		if seen[t.Name] {
			return UseReusable
		}
		if td := vs.prog.LookupType(t.Name); td != nil && td.Body != nil {
			seen[t.Name] = true
			defer delete(seen, t.Name)
			return vs.typeDisciplineVisited(td.Body, seen, seenPtrs, depth+1)
		}
		return UseReusable
	case TypeTuple:
		res := UseReusable
		for _, e := range t.Elems {
			res = combineUse(res, vs.typeDisciplineVisited(e, seen, seenPtrs, depth+1))
		}
		return res
	case TypeRecord:
		res := UseReusable
		for _, f := range t.Fields {
			res = combineUse(res, vs.typeDisciplineVisited(f.Type, seen, seenPtrs, depth+1))
		}
		return res
	case TypeChoice:
		res := UseReusable
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				res = combineUse(res, vs.typeDisciplineVisited(f.Type, seen, seenPtrs, depth+1))
			}
		}
		return res
	case TypeOption, TypeSeq, TypeQueue, TypePQueue, TypeSet, TypeArena, TypeJsonPresence:
		return vs.typeDisciplineVisited(t.Elem, seen, seenPtrs, depth+1)
	case TypeResult:
		return combineUse(vs.typeDisciplineVisited(t.Elem, seen, seenPtrs, depth+1), vs.typeDisciplineVisited(t.Err, seen, seenPtrs, depth+1))
	case TypeMap:
		return combineUse(vs.typeDisciplineVisited(t.Key, seen, seenPtrs, depth+1), vs.typeDisciplineVisited(t.Elem, seen, seenPtrs, depth+1))
	default:
		return UseReusable
	}
}

func (vs *verifyState) containsHostHandle(t *Type) bool {
	return vs.containsHostHandleVisited(t, map[string]bool{})
}

func (vs *verifyState) containsHostHandleVisited(t *Type, seen map[string]bool) bool {
	return vs.containsHostHandleDepth(t, seen, nil, 0)
}

func (vs *verifyState) containsHostHandleDepth(t *Type, seen map[string]bool, seenPtrs map[*Type]bool, depth int) bool {
	if t == nil || depth > maxVerifyDepth {
		return false
	}
	if seenPtrs != nil && seenPtrs[t] {
		return false
	}
	switch t.Kind {
	case TypeHostHandle:
		return true
	}
	if seenPtrs == nil {
		seenPtrs = make(map[*Type]bool)
	}
	seenPtrs[t] = true
	defer delete(seenPtrs, t)
	switch t.Kind {
	case TypeNamed:
		if seen[t.Name] {
			return false
		}
		if td := vs.prog.LookupType(t.Name); td != nil && td.Body != nil {
			seen[t.Name] = true
			defer delete(seen, t.Name)
			return vs.containsHostHandleDepth(td.Body, seen, seenPtrs, depth+1)
		}
		return false
	case TypeTuple:
		for _, e := range t.Elems {
			if vs.containsHostHandleDepth(e, seen, seenPtrs, depth+1) {
				return true
			}
		}
		return false
	case TypeRecord:
		for _, f := range t.Fields {
			if vs.containsHostHandleDepth(f.Type, seen, seenPtrs, depth+1) {
				return true
			}
		}
		return false
	case TypeChoice:
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				if vs.containsHostHandleDepth(f.Type, seen, seenPtrs, depth+1) {
					return true
				}
			}
		}
		return false
	case TypeOption, TypeJsonPresence, TypeSeq, TypeSet, TypeQueue, TypeArena, TypeRef, TypeTicket, TypeContinuation, TypeChannel:
		return vs.containsHostHandleDepth(t.Elem, seen, seenPtrs, depth+1)
	case TypePQueue:
		return vs.containsHostHandleDepth(t.Elem, seen, seenPtrs, depth+1) || vs.containsHostHandleDepth(t.Priority, seen, seenPtrs, depth+1)
	case TypeMap:
		return vs.containsHostHandleDepth(t.Key, seen, seenPtrs, depth+1) || vs.containsHostHandleDepth(t.Elem, seen, seenPtrs, depth+1)
	case TypeResult:
		return vs.containsHostHandleDepth(t.Elem, seen, seenPtrs, depth+1) || vs.containsHostHandleDepth(t.Err, seen, seenPtrs, depth+1)
	case TypeActorRef:
		return vs.containsHostHandleDepth(t.Msg, seen, seenPtrs, depth+1) || vs.containsHostHandleDepth(t.Reply, seen, seenPtrs, depth+1)
	case TypeClosure:
		for _, cv := range t.ClosureVariants {
			for _, f := range cv.EnvFields {
				if vs.containsHostHandleDepth(f.Type, seen, seenPtrs, depth+1) {
					return true
				}
			}
		}
		return false
	default:
		return false
	}
}

func (vs *verifyState) isValidCast(from, to *Type) bool {
	if from == nil || to == nil {
		return false
	}
	rf := vs.resolveType(from)
	rt := vs.resolveType(to)
	if rf == nil || rt == nil {
		return false
	}
	if rt.Kind == TypeNever {
		return rf.Kind == TypeNever
	}
	if rf.Kind == TypeNever {
		return true
	}
	if vs.typesMatch(from, to) {
		return true
	}
	if IsNumeric(rf) && IsNumeric(rt) {
		return true
	}
	if rt.Kind == TypeResult {
		// Explicit checked narrowing/fallible cast returning Result<Target, E>.
		rOk := vs.resolveType(rt.Elem)
		if rOk == nil {
			return false
		}
		if IsNumeric(rf) && IsNumeric(rOk) {
			return true
		}
		if rf.Kind == rOk.Kind {
			switch rf.Kind {
			case TypeUtf8, TypeBytes, TypeTimestamp, TypeDuration:
				return true
			case TypeSeq, TypeSet, TypeQueue:
				return vs.typesMatch(rf.Elem, rOk.Elem)
			case TypeMap:
				return vs.typesMatch(rf.Key, rOk.Key) && vs.typesMatch(rf.Elem, rOk.Elem)
			case TypePQueue:
				return vs.typesMatch(rf.Elem, rOk.Elem) && vs.typesMatch(rf.Priority, rOk.Priority) && rf.Order == rOk.Order
			}
		}
		return false
	}
	// Plain (non-Result) collection/string/bytes casts must only widen bounds, never narrow silently.
	if rf.Kind == rt.Kind {
		switch rf.Kind {
		case TypeTimestamp, TypeDuration:
			return true
		case TypeUtf8, TypeBytes:
			return rt.Min <= rf.Min && rt.Max >= rf.Max
		case TypeSeq:
			return rt.Min <= rf.Min && rt.Max >= rf.Max && vs.typesMatch(rf.Elem, rt.Elem)
		case TypeSet, TypeQueue:
			return rt.Max >= rf.Max && vs.typesMatch(rf.Elem, rt.Elem)
		case TypeMap:
			return rt.Max >= rf.Max && vs.typesMatch(rf.Key, rt.Key) && vs.typesMatch(rf.Elem, rt.Elem)
		case TypePQueue:
			return rt.Max >= rf.Max && vs.typesMatch(rf.Elem, rt.Elem) && vs.typesMatch(rf.Priority, rt.Priority) && rf.Order == rt.Order
		}
	}
	return false
}

func isValidNaNPolicy(p NaNPolicy) bool {
	return p == NaNReject || p == NaNCanonical || p == NaNAllow
}

func isValidInfPolicy(p InfPolicy) bool {
	return p == InfReject || p == InfAllow
}

func isValidSortOrder(o SortOrder) bool {
	return o == OrderAsc || o == OrderDesc
}

func isValidOverflow(o OverflowPolicy) bool {
	return o == "" || o == OverflowChecked || o == OverflowSaturating || o == OverflowExact
}

func isValidEffectKind(k EffectKind) bool {
	switch k {
	case EffPure, EffFail, EffAwait, EffClock, EffRand, EffStore, EffSpawn,
		EffSend, EffSupervise, EffCompensate, EffCheckpoint, EffPresent, EffStream, EffExternal:
		return true
	default:
		return false
	}
}

func isValidDelivery(d DeliverySemantics) bool {
	return d == DeliveryAtMostOnce || d == DeliveryAtLeastOnceIdempotent || d == DeliveryReconcileRequired
}

func isValidBackoff(b BackoffKind) bool {
	return b == "" || b == BackoffFixed || b == BackoffLinear || b == BackoffExponential
}

func isValidBackpressure(b BackpressurePolicy) bool {
	return b == "" || b == BackpressureReject || b == BackpressureDropNewest || b == BackpressureBoundedBuffer || b == BackpressureBlockFail
}

func isValidSupervisionStrategy(s SupervisionStrategy) bool {
	return s == SuperviseOneForOne || s == SuperviseOneForAll || s == SuperviseRestForOne
}

func isValidRestartPolicy(r RestartPolicy) bool {
	return r == RestartPermanent || r == RestartTransient || r == RestartTemporary
}

func isValidStoreKind(k StoreKind) bool {
	return k == StoreKV || k == StoreRelational || k == StoreEventLog || k == StoreDocument
}

func isValidVNodeKind(k VNodeKind) bool {
	switch k {
	case VNodeElement, VNodeText, VNodeBoundText, VNodeIf, VNodeKeyedEach,
		VNodeVirtualList, VNodeTable, VNodeDialog, VNodeForm, VNodeSVG, VNodeCanvas, VNodeComponent:
		return true
	default:
		return false
	}
}

// exprFitsType verifies whether expr of inferred type actual is assignable to expected,
// allowing bounded literal refinement and subrange narrowing (e.g. Utf8<1,32> -> Utf8<0,64>).
func (vs *verifyState) exprFitsType(e *Expr, actual, expected *Type) bool {
	if actual == nil || expected == nil {
		return actual == nil && expected == nil
	}
	ra := vs.resolveType(actual)
	rb := vs.resolveType(expected)
	if ra == nil || rb == nil {
		return ra == nil && rb == nil
	}
	if rb.Kind == TypeNever {
		return ra.Kind == TypeNever
	}
	if vs.typesMatch(actual, expected) {
		return true
	}
	if e != nil && e.Kind == ExprConst {
		switch e.ConstKind {
		case ConstString:
			if rb.Kind == TypeUtf8 {
				n := uint64(len(e.StrVal))
				return n >= rb.Min && n <= rb.Max
			}
		case ConstBytes:
			if rb.Kind == TypeBytes {
				n := uint64(len(e.BytesVal))
				return n >= rb.Min && n <= rb.Max
			}
		}
	}
	if ra.Kind == rb.Kind {
		switch ra.Kind {
		case TypeUtf8, TypeBytes:
			return ra.Min >= rb.Min && ra.Max <= rb.Max
		case TypeSeq:
			return ra.Min >= rb.Min && ra.Max <= rb.Max && vs.typesMatch(ra.Elem, rb.Elem)
		}
	}
	return false
}

func (vs *verifyState) requireEffect(ctx *checkCtx, eff string, sp Span, desc string) {
	if ctx.fn == nil {
		return
	}
	if !ctx.fn.Effects.Contains(eff) {
		vs.addDiag(NewDiag(ErrEffect, sp, "%s requires effect %q not declared in function %s (%s)", desc, eff, ctx.fn.Name, ctx.fn.Effects.String()))
	}
}

func (vs *verifyState) verifyCallGraphCycles() {
	// Detect direct and mutual recursion without explicit MaxWork bound using Tarjan SCC.
	names := make([]string, 0, len(vs.prog.Functions))
	for _, fn := range vs.prog.Functions {
		names = append(names, fn.Name)
	}
	sort.Strings(names)

	index := 0
	indices := make(map[string]int, len(names))
	lowlink := make(map[string]int, len(names))
	onStack := make(map[string]bool, len(names))
	var stack []string
	var sccs [][]string

	var strongConnect func(fnName string)
	strongConnect = func(fnName string) {
		index++
		indices[fnName] = index
		lowlink[fnName] = index
		stack = append(stack, fnName)
		onStack[fnName] = true

		callees := append([]string(nil), vs.callGraph[fnName]...)
		sort.Strings(callees)
		for _, cal := range callees {
			if indices[cal] == 0 {
				strongConnect(cal)
				if lowlink[cal] < lowlink[fnName] {
					lowlink[fnName] = lowlink[cal]
				}
			} else if onStack[cal] {
				if indices[cal] < lowlink[fnName] {
					lowlink[fnName] = indices[cal]
				}
			}
		}

		if lowlink[fnName] == indices[fnName] {
			var scc []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				scc = append(scc, w)
				if w == fnName {
					break
				}
			}
			sccs = append(sccs, scc)
		}
	}

	for _, name := range names {
		if indices[name] == 0 {
			strongConnect(name)
		}
	}

	for _, scc := range sccs {
		cyclic := len(scc) > 1
		if !cyclic && len(scc) == 1 {
			self := scc[0]
			for _, cal := range vs.callGraph[self] {
				if cal == self {
					cyclic = true
					break
				}
			}
		}
		if !cyclic {
			continue
		}
		sort.Strings(scc)
		for _, name := range scc {
			fn := vs.prog.LookupFunc(name)
			if fn != nil && fn.MaxWork == 0 {
				vs.addDiag(NewDiag(ErrRecur, fn.Span, "recursive function %q requires explicit positive MaxWork bound", name))
			}
		}
	}
}
