package bounds

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const maxCoverageWitnesses = 16

// SwitchColumnKind classifies the domain of a SwitchDAG input column.
type SwitchColumnKind string

const (
	SwitchColBool   SwitchColumnKind = "bool"
	SwitchColInt    SwitchColumnKind = "int"
	SwitchColString SwitchColumnKind = "string"
	SwitchColCtor   SwitchColumnKind = "ctor"
	SwitchColOpen   SwitchColumnKind = "open"
)

// SwitchNodeKind identifies the dispatch operation performed by a SwitchNode.
type SwitchNodeKind string

const (
	SwitchNodeLeaf     SwitchNodeKind = "leaf"
	SwitchNodeGuard    SwitchNodeKind = "guard"
	SwitchNodeBool     SwitchNodeKind = "bool"
	SwitchNodeIntRange SwitchNodeKind = "int_range"
	SwitchNodeCtor     SwitchNodeKind = "ctor"
	SwitchNodeStringEq SwitchNodeKind = "string_eq"
	SwitchNodeContains SwitchNodeKind = "contains"
)

// SwitchPath addresses either a root scrutinee column (len(Fields) == 0)
// or a nested constructor/tuple payload slot projected from Column.
type SwitchPath struct {
	Column int   `json:"col"`
	Fields []int `json:"fields,omitempty"`
}

func (p SwitchPath) String() string {
	if len(p.Fields) == 0 {
		return strconv.Itoa(p.Column)
	}
	var b strings.Builder
	b.WriteString(strconv.Itoa(p.Column))
	for _, f := range p.Fields {
		b.WriteByte('.')
		b.WriteString(strconv.Itoa(f))
	}
	return b.String()
}

func (p SwitchPath) child(field int) SwitchPath {
	cp := make([]int, len(p.Fields)+1)
	copy(cp, p.Fields)
	cp[len(p.Fields)] = field
	return SwitchPath{Column: p.Column, Fields: cp}
}

// SwitchColumn summarizes one root scrutinee column for target backends.
type SwitchColumn struct {
	Name   string           `json:"name"`
	Kind   SwitchColumnKind `json:"kind"`
	IsOpen bool             `json:"is_open,omitempty"`
	Low    string           `json:"low,omitempty"`
	High   string           `json:"high,omitempty"`
	Ctors  []string         `json:"ctors,omitempty"`
}

// SwitchIntCase maps a closed inclusive integer interval [Low, High] to Target.
type SwitchIntCase struct {
	Low    string `json:"low"`
	High   string `json:"high"`
	Target int    `json:"target"`
}

// SwitchCtorCase matches constructor Ctor (or tuple when IsTuple is true) and projects SubCols.
type SwitchCtorCase struct {
	Ctor    string       `json:"ctor"`
	IsTuple bool         `json:"is_tuple,omitempty"`
	Arity   int          `json:"arity"`
	SubCols []SwitchPath `json:"sub_paths,omitempty"`
	Target  int          `json:"target"`
}

// SwitchStringCase matches exact string Value and branches to Target.
type SwitchStringCase struct {
	Value  string `json:"value"`
	Target int    `json:"target"`
}

// SwitchNode is one hash-consed node inside a SwitchDAG.
type SwitchNode struct {
	ID            int                `json:"id"`
	Kind          SwitchNodeKind     `json:"kind"`
	Path          SwitchPath         `json:"path,omitempty"`
	ArmIndex      int                `json:"arm_index,omitempty"`
	FailTarget    int                `json:"fail_target,omitempty"`
	FalseTarget   int                `json:"false_target,omitempty"`
	TrueTarget    int                `json:"true_target,omitempty"`
	IntCases      []SwitchIntCase    `json:"int_cases,omitempty"`
	CtorCases     []SwitchCtorCase   `json:"ctor_cases,omitempty"`
	StringCases   []SwitchStringCase `json:"string_cases,omitempty"`
	SetName       string             `json:"set_name,omitempty"`
	MatchTarget   int                `json:"match_target,omitempty"`
	MissTarget    int                `json:"miss_target,omitempty"`
	DefaultTarget int                `json:"default_target"`
}

// SwitchDAG is a canonical, hash-consed, interval-partitioned Maranget decision
// DAG shared by coverage analysis, decision tables, and target code generators.
type SwitchDAG struct {
	Columns       []SwitchColumn `json:"columns"`
	Nodes         []SwitchNode   `json:"nodes"`
	Root          int            `json:"root"`
	ReachableArms []int          `json:"reachable_arms,omitempty"`
	HasUncovered  bool           `json:"has_uncovered,omitempty"`
	MaxDepth      int            `json:"max_depth"`
	SplitBudget   int            `json:"split_budget_used"`
}

// CheckCoverage checks pattern matrix exhaustiveness (F4-COVER), shadowing (F4-SHADOW),
// and proof-step limits (F4-LIMIT) via interval-partitioned Maranget specialization
// and the necessary-column heuristic.
func (p *Prover) CheckCoverage(cols []spec.CoverageColumn, rows []spec.CoverageRow, prof spec.Profile, span spec.Span) (spec.CoverageResult, []*spec.Diag) {
	return CheckCoverage(cols, rows, prof, span)
}

// CheckCoverage is the standalone form of Prover.CheckCoverage.
func CheckCoverage(cols []spec.CoverageColumn, rows []spec.CoverageRow, prof spec.Profile, span spec.Span) (spec.CoverageResult, []*spec.Diag) {
	_, res, diags := CompileSwitchDAG(cols, rows, prof, span)
	return res, diags
}

// CompileSwitchDAG checks pattern coverage/shadowing via interval-partitioned
// Maranget specialization with necessary-column selection and produces a
// hash-consed SwitchDAG shared across Fari 4 targets.
func CompileSwitchDAG(cols []spec.CoverageColumn, rows []spec.CoverageRow, prof spec.Profile, span spec.Span) (*SwitchDAG, spec.CoverageResult, []*spec.Diag) {
	maxEnum := prof.MaxFiniteEnum
	if maxEnum <= 0 {
		maxEnum = spec.DefaultMaxFiniteEnum
	}
	maxSplits := prof.MaxProofStepsAndSplits
	if maxSplits <= 0 {
		maxSplits = spec.DefaultMaxProofStepsAndSplits
	}

	if len(cols) == 0 {
		dag := &SwitchDAG{Root: -1}
		if len(rows) > 0 {
			for _, r := range rows {
				if !r.Guarded && len(r.Patterns) == 0 {
					dag.Nodes = []SwitchNode{{ID: 0, Kind: SwitchNodeLeaf, ArmIndex: r.Index, DefaultTarget: -1}}
					dag.Root = 0
					dag.ReachableArms = []int{r.Index}
					break
				}
			}
		}
		return dag, spec.CoverageResult{Exhaustive: true}, nil
	}

	hasOpen := false
	hasEmpty := false
	bigTotal := big.NewInt(1)
	allFinite := true
	for _, c := range cols {
		card, finite := colCardinalityBig(c)
		if !finite {
			hasOpen = true
			allFinite = false
			continue
		}
		if card.Sign() == 0 {
			hasEmpty = true
			bigTotal.SetInt64(0)
		} else if allFinite {
			bigTotal.Mul(bigTotal, card)
		}
	}

	// Empty scrutinee domain (e.g. Fin<0> or GADT with all variants impossible) is
	// vacuously exhaustive; every arm is unreachable/shadowed.
	if hasEmpty {
		res := spec.CoverageResult{Exhaustive: true}
		var diags []*spec.Diag
		for i, r := range rows {
			res.ShadowedRows = append(res.ShadowedRows, i)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, rowSpan(r, span),
				"match arm %d is unreachable (empty scrutinee domain)", i))
		}
		dag := &SwitchDAG{
			Columns: buildSwitchColumns(cols),
			Nodes:   []SwitchNode{{ID: 0, Kind: SwitchNodeLeaf, ArmIndex: -1, DefaultTarget: -1}},
			Root:    0,
		}
		return dag, res, diags
	}

	// Preserve finite enum cap rejection on degenerately empty arm lists so legacy
	// callers testing MaxFiniteEnum without arms behave consistently, while running
	// interval-partitioned Maranget without any 4096 cap on all actual pattern matches.
	if len(rows) == 0 && !hasOpen && maxEnum > 0 && bigTotal.Cmp(big.NewInt(int64(maxEnum))) > 0 {
		return nil, spec.CoverageResult{}, []*spec.Diag{
			spec.NewDiag(spec.ErrLimit, span, "finite pattern domain exceeds MaxFiniteEnum (%d)", maxEnum),
		}
	}

	// Validate arm pattern arities; mismatched rows are unreachable and excluded.
	activeCols := make([]activeCol, len(cols))
	for i, c := range cols {
		activeCols[i] = activeCol{Path: SwitchPath{Column: i}, Col: c}
	}
	activeRows := make([]activeRow, 0, len(rows))
	armReached := make([]bool, len(rows))
	invalidArity := make([]bool, len(rows))
	for i, r := range rows {
		if len(r.Patterns) != len(cols) {
			invalidArity[i] = true
			continue
		}
		activeRows = append(activeRows, activeRow{
			ArmIndex: i,
			Patterns: r.Patterns,
			Guarded:  r.Guarded,
		})
	}

	b := &dagBuilder{
		rootCols:   cols,
		maxSplits:  maxSplits,
		armReached: armReached,
		intern:     make(map[string]int),
		memo:       make(map[string]dagMemo),
	}
	rootID, coveredBig, missingBig, depth, hasUncov, limitHit := b.compile(activeCols, activeRows)
	if limitHit {
		return nil, spec.CoverageResult{}, []*spec.Diag{
			spec.NewDiag(spec.ErrLimit, span,
				"pattern coverage analysis exceeded MaxProofStepsAndSplits (%d)", maxSplits),
		}
	}

	reachable := make([]int, 0, len(rows))
	for i, ok := range armReached {
		if ok {
			reachable = append(reachable, i)
		}
	}

	dag := &SwitchDAG{
		Columns:       buildSwitchColumns(cols),
		Nodes:         b.nodes,
		Root:          rootID,
		ReachableArms: reachable,
		HasUncovered:  hasUncov,
		MaxDepth:      depth,
		SplitBudget:   b.splits,
	}

	var witnesses []string
	if hasUncov {
		witnesses = collectDAGWitnesses(dag, cols, maxCoverageWitnesses)
	}

	var totalTuples, covered, missingCount int
	maxIntBig := big.NewInt(int64(math.MaxInt))
	if allFinite && bigTotal.Cmp(maxIntBig) <= 0 {
		totalTuples = int(bigTotal.Int64())
		if coveredBig != nil && coveredBig.Cmp(maxIntBig) <= 0 {
			covered = int(coveredBig.Int64())
		}
		if missingBig != nil && missingBig.Cmp(maxIntBig) <= 0 {
			missingCount = int(missingBig.Int64())
		} else {
			missingCount = len(witnesses)
		}
	} else {
		missingCount = len(witnesses)
	}

	var diags []*spec.Diag
	var shadowed []int
	for i, r := range rows {
		if invalidArity[i] {
			shadowed = append(shadowed, i)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, rowSpan(r, span),
				"match arm %d is unreachable (pattern arity %d does not match %d scrutinees)",
				i, len(r.Patterns), len(cols)))
			continue
		}
		if !armReached[i] {
			shadowed = append(shadowed, i)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, rowSpan(r, span),
				"match arm %d is unreachable (shadowed by earlier arms)", i))
		}
	}

	res := spec.CoverageResult{
		Exhaustive:   !hasUncov,
		TotalTuples:  totalTuples,
		Covered:      covered,
		MissingCount: missingCount,
		Witnesses:    witnesses,
		ShadowedRows: shadowed,
	}
	if hasUncov {
		var d *spec.Diag
		if totalTuples > 0 {
			d = spec.NewDiag(spec.ErrCover, span,
				"non-exhaustive match: %d of %d cases uncovered", missingCount, totalTuples)
		} else {
			d = spec.NewDiag(spec.ErrCover, span, "non-exhaustive match: missing case(s)")
		}
		if len(witnesses) > 0 {
			d.WithWitness(strings.Join(witnesses, "; "))
		}
		diags = append([]*spec.Diag{d}, diags...)
	}
	return dag, res, diags
}

type activeCol struct {
	Path SwitchPath
	Col  spec.CoverageColumn
}

type activeRow struct {
	ArmIndex int
	Patterns []spec.Pattern
	Guarded  bool
}

type dagMemo struct {
	nodeID   int
	reached  []int
	covered  *big.Int
	missing  *big.Int
	depth    int
	hasUncov bool
}

type dagBuilder struct {
	rootCols   []spec.CoverageColumn
	maxSplits  int
	splits     int
	armReached []bool
	nodes      []SwitchNode
	intern     map[string]int
	memo       map[string]dagMemo
}

func (b *dagBuilder) consumeBudget() bool {
	b.splits++
	return b.splits > b.maxSplits
}

func (b *dagBuilder) internNode(n SwitchNode) int {
	key := canonicalNodeKey(n)
	if id, ok := b.intern[key]; ok {
		return id
	}
	n.ID = len(b.nodes)
	b.nodes = append(b.nodes, n)
	b.intern[key] = n.ID
	return n.ID
}

func canonicalNodeKey(n SwitchNode) string {
	var b strings.Builder
	b.WriteString(string(n.Kind))
	b.WriteByte('|')
	b.WriteString(n.Path.String())
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(n.ArmIndex))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(n.FailTarget))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(n.FalseTarget))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(n.TrueTarget))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(n.DefaultTarget))
	b.WriteByte('|')
	b.WriteString(n.SetName)
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(n.MatchTarget))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(n.MissTarget))
	for _, ic := range n.IntCases {
		b.WriteByte(';')
		b.WriteString(ic.Low)
		b.WriteString("..")
		b.WriteString(ic.High)
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(ic.Target))
	}
	for _, cc := range n.CtorCases {
		b.WriteByte(';')
		if cc.IsTuple {
			b.WriteByte('T')
		}
		b.WriteString(cc.Ctor)
		b.WriteByte('/')
		b.WriteString(strconv.Itoa(cc.Arity))
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(cc.Target))
	}
	for _, sc := range n.StringCases {
		b.WriteByte(';')
		b.WriteString(strconv.Quote(sc.Value))
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(sc.Target))
	}
	return b.String()
}

func (b *dagBuilder) compile(cols []activeCol, rows []activeRow) (nodeID int, covered, missing *big.Int, depth int, hasUncov bool, limitHit bool) {
	if b.consumeBudget() {
		return -1, nil, nil, 0, false, true
	}

	// Empty matrix: every tuple in the remaining domain is uncovered.
	if len(rows) == 0 {
		id := b.internNode(SwitchNode{Kind: SwitchNodeLeaf, ArmIndex: -1, DefaultTarget: -1})
		miss, fin := colsCardinalityBig(cols)
		if !fin {
			miss = nil
		}
		cov := big.NewInt(0)
		return id, cov, miss, 1, true, false
	}

	// First row is all wildcards/variables: matches immediately (or tests guard).
	if len(cols) == 0 || rowAllWildOrVar(rows[0].Patterns) {
		b.armReached[rows[0].ArmIndex] = true
		if !rows[0].Guarded {
			id := b.internNode(SwitchNode{Kind: SwitchNodeLeaf, ArmIndex: rows[0].ArmIndex, DefaultTarget: -1})
			cov, fin := colsCardinalityBig(cols)
			if !fin {
				cov = nil
			}
			return id, cov, big.NewInt(0), 1, false, false
		}
		failID, failCov, failMiss, failDepth, failUncov, lim := b.compile(cols, rows[1:])
		if lim {
			return -1, nil, nil, 0, false, true
		}
		id := b.internNode(SwitchNode{
			Kind:          SwitchNodeGuard,
			ArmIndex:      rows[0].ArmIndex,
			FailTarget:    failID,
			DefaultTarget: -1,
		})
		return id, failCov, failMiss, failDepth + 1, failUncov, false
	}

	mkey := matrixMemoKey(cols, rows)
	if m, ok := b.memo[mkey]; ok {
		for _, arm := range m.reached {
			b.armReached[arm] = true
		}
		var covCopy, missCopy *big.Int
		if m.covered != nil {
			covCopy = new(big.Int).Set(m.covered)
		}
		if m.missing != nil {
			missCopy = new(big.Int).Set(m.missing)
		}
		return m.nodeID, covCopy, missCopy, m.depth, m.hasUncov, false
	}

	savedReached := append([]bool(nil), b.armReached...)
	colIdx := selectNecessaryColumn(cols, rows)
	col := cols[colIdx]
	restCols := removeActiveCol(cols, colIdx)

	var outID int
	var outCov, outMiss *big.Int
	var outDepth int
	var outUncov bool

	switch {
	case col.Col.IsBool:
		outID, outCov, outMiss, outDepth, outUncov, limitHit = b.splitBool(col, colIdx, restCols, rows)
	case col.Col.HasRange:
		outID, outCov, outMiss, outDepth, outUncov, limitHit = b.splitIntRange(col, colIdx, restCols, rows)
	case !isColOpen(col.Col):
		outID, outCov, outMiss, outDepth, outUncov, limitHit = b.splitClosedCtor(col, colIdx, restCols, rows)
	default:
		outID, outCov, outMiss, outDepth, outUncov, limitHit = b.splitOpen(cols, colIdx, restCols, rows)
	}

	if limitHit {
		return -1, nil, nil, 0, false, true
	}

	var newlyReached []int
	for i, now := range b.armReached {
		if now && !savedReached[i] {
			newlyReached = append(newlyReached, i)
		}
	}
	var covMemo, missMemo *big.Int
	if outCov != nil {
		covMemo = new(big.Int).Set(outCov)
	}
	if outMiss != nil {
		missMemo = new(big.Int).Set(outMiss)
	}
	b.memo[mkey] = dagMemo{
		nodeID:   outID,
		reached:  newlyReached,
		covered:  covMemo,
		missing:  missMemo,
		depth:    outDepth,
		hasUncov: outUncov,
	}
	return outID, outCov, outMiss, outDepth, outUncov, false
}

// selectNecessaryColumn applies Maranget's necessary-column heuristic (p/d/s):
// it only considers columns where rows[0] has a non-wildcard pattern (avoiding
// useless splitting of rows[0]), then prefers structural tests over ContainsPat,
// longer non-wildcard prefixes down rows (p), fewer wildcard rows D(P), and
// smaller branching signatures S(c,P).
func selectNecessaryColumn(cols []activeCol, rows []activeRow) int {
	bestIdx := -1
	bestContains := true
	bestPrefix := -1
	bestWilds := math.MaxInt
	bestBranches := math.MaxInt

	for c := range cols {
		if isWildOrVar(rows[0].Patterns[c]) {
			continue
		}
		_, isContains := rows[0].Patterns[c].(*spec.ContainsPat)
		prefix := 0
		for _, r := range rows {
			if isWildOrVar(r.Patterns[c]) {
				break
			}
			prefix++
		}
		wilds := 0
		for _, r := range rows {
			if isWildOrVar(r.Patterns[c]) {
				wilds++
			}
		}
		branches := estimateColBranches(cols[c].Col, rows, c)

		better := false
		if bestIdx < 0 {
			better = true
		} else if isContains != bestContains {
			better = !isContains
		} else if prefix != bestPrefix {
			better = prefix > bestPrefix
		} else if wilds != bestWilds {
			better = wilds < bestWilds
		} else if branches != bestBranches {
			better = branches < bestBranches
		}
		if better {
			bestIdx = c
			bestContains = isContains
			bestPrefix = prefix
			bestWilds = wilds
			bestBranches = branches
		}
	}
	if bestIdx < 0 {
		return 0
	}
	return bestIdx
}

func estimateColBranches(col spec.CoverageColumn, rows []activeRow, colIdx int) int {
	if col.IsBool {
		return 2
	}
	if len(col.Variants) > 0 && !isColOpen(col) {
		n := 0
		for _, v := range col.Variants {
			if !v.Impossible {
				n++
			}
		}
		if n > 0 {
			return n
		}
	}
	seen := 0
	for _, r := range rows {
		if !isWildOrVar(r.Patterns[colIdx]) {
			seen++
		}
	}
	return seen + 1
}

func (b *dagBuilder) splitBool(col activeCol, colIdx int, restCols []activeCol, rows []activeRow) (int, *big.Int, *big.Int, int, bool, bool) {
	fRows := specializeBoolRows(rows, colIdx, false)
	tRows := specializeBoolRows(rows, colIdx, true)

	fID, fCov, fMiss, fDepth, fUncov, lim := b.compile(restCols, fRows)
	if lim {
		return -1, nil, nil, 0, false, true
	}
	tID, tCov, tMiss, tDepth, tUncov, lim := b.compile(restCols, tRows)
	if lim {
		return -1, nil, nil, 0, false, true
	}

	cov := addOptBig(fCov, tCov)
	miss := addOptBig(fMiss, tMiss)
	depth := max(fDepth, tDepth) + 1
	uncov := fUncov || tUncov

	if fID == tID {
		return fID, cov, miss, max(fDepth, tDepth), uncov, false
	}
	id := b.internNode(SwitchNode{
		Kind:          SwitchNodeBool,
		Path:          col.Path,
		FalseTarget:   fID,
		TrueTarget:    tID,
		DefaultTarget: -1,
	})
	return id, cov, miss, depth, uncov, false
}

func (b *dagBuilder) splitIntRange(col activeCol, colIdx int, restCols []activeCol, rows []activeRow) (int, *big.Int, *big.Int, int, bool, bool) {
	domLo, domHi := col.Col.RangeLow, col.Col.RangeHigh
	if domLo == nil || domHi == nil || domHi.Cmp(domLo) < 0 {
		id := b.internNode(SwitchNode{Kind: SwitchNodeLeaf, ArmIndex: -1, DefaultTarget: -1})
		return id, big.NewInt(0), big.NewInt(0), 1, false, false
	}
	return b.splitIntIntervals(col, colIdx, restCols, rows, domLo, domHi, true)
}

func (b *dagBuilder) splitIntIntervals(col activeCol, colIdx int, restCols []activeCol, rows []activeRow, domLo, domHi *big.Int, bounded bool) (int, *big.Int, *big.Int, int, bool, bool) {
	var pts []*big.Int
	var endExcl *big.Int
	if bounded {
		endExcl = new(big.Int).Add(domHi, bigOne)
		pts = []*big.Int{new(big.Int).Set(domLo), endExcl}
	}
	for _, r := range rows {
		a, hi, ok := patternIntRange(r.Patterns[colIdx])
		if !ok {
			continue
		}
		if bounded {
			if hi.Cmp(domLo) < 0 || a.Cmp(domHi) > 0 {
				continue
			}
			if a.Cmp(domLo) > 0 && a.Cmp(endExcl) < 0 {
				pts = append(pts, new(big.Int).Set(a))
			}
			bNext := new(big.Int).Add(hi, bigOne)
			if bNext.Cmp(domLo) > 0 && bNext.Cmp(endExcl) < 0 {
				pts = append(pts, bNext)
			}
		} else {
			pts = append(pts, new(big.Int).Set(a), new(big.Int).Add(hi, bigOne))
		}
	}
	pts = uniqueSortedBigs(pts)

	type intSegment struct {
		lo, hi *big.Int
		target int
		length *big.Int
	}
	type compiledGroup struct {
		nodeID int
		cov    *big.Int
		miss   *big.Int
		depth  int
		uncov  bool
	}

	wildRows := wildOnlyRows(rows, colIdx)
	wildSig := activeRowSetSignature(wildRows)
	groups := make(map[string]compiledGroup)

	totalCov := big.NewInt(0)
	totalMiss := big.NewInt(0)
	allFin := bounded
	maxChildDepth := 0
	anyUncov := false

	if !bounded {
		id, _, _, d, u, lim := b.compile(restCols, wildRows)
		if lim {
			return -1, nil, nil, 0, false, true
		}
		groups[wildSig] = compiledGroup{nodeID: id, depth: d, uncov: u}
		maxChildDepth = d
		anyUncov = u
	}

	segs := make([]intSegment, 0, max(0, len(pts)-1))
	for i := 0; i+1 < len(pts); i++ {
		s := pts[i]
		e := new(big.Int).Sub(pts[i+1], bigOne)
		subRows := specializeIntIntervalRows(rows, colIdx, s, e)
		sig := activeRowSetSignature(subRows)

		grp, seen := groups[sig]
		if !seen {
			id, cov, miss, d, u, lim := b.compile(restCols, subRows)
			if lim {
				return -1, nil, nil, 0, false, true
			}
			grp = compiledGroup{nodeID: id, cov: cov, miss: miss, depth: d, uncov: u}
			groups[sig] = grp
		}

		segLen := new(big.Int).Add(new(big.Int).Sub(e, s), bigOne)
		if bounded {
			if grp.cov == nil || grp.miss == nil {
				allFin = false
			} else if allFin {
				totalCov.Add(totalCov, new(big.Int).Mul(grp.cov, segLen))
				totalMiss.Add(totalMiss, new(big.Int).Mul(grp.miss, segLen))
			}
		}
		if grp.depth > maxChildDepth {
			maxChildDepth = grp.depth
		}
		if grp.uncov {
			anyUncov = true
		}
		segs = append(segs, intSegment{lo: s, hi: e, target: grp.nodeID, length: segLen})
	}

	if !allFin {
		totalCov = nil
		totalMiss = nil
	}

	if bounded && len(segs) > 0 {
		allSame := true
		firstTarget := segs[0].target
		for _, seg := range segs[1:] {
			if seg.target != firstTarget {
				allSame = false
				break
			}
		}
		if allSame {
			return firstTarget, totalCov, totalMiss, maxChildDepth, anyUncov, false
		}
	}

	// Lift wild-fallback target into DefaultTarget so open/large ranges keep IntCases minimal.
	defaultTarget := -1
	if wildGrp, ok := groups[wildSig]; ok {
		defaultTarget = wildGrp.nodeID
	} else if bounded && len(segs) > 2 {
		weightByTarget := make(map[int]*big.Int)
		var bestW *big.Int
		bestT := -1
		for _, seg := range segs {
			w := weightByTarget[seg.target]
			if w == nil {
				w = new(big.Int)
				weightByTarget[seg.target] = w
			}
			w.Add(w, seg.length)
			if bestW == nil || w.Cmp(bestW) > 0 || (w.Cmp(bestW) == 0 && seg.target < bestT) {
				bestW = new(big.Int).Set(w)
				bestT = seg.target
			}
		}
		defaultTarget = bestT
	}

	var cases []SwitchIntCase
	for _, seg := range segs {
		if seg.target == defaultTarget {
			continue
		}
		if n := len(cases); n > 0 && cases[n-1].Target == seg.target && isAdjacentInterval(cases[n-1].High, seg.lo) {
			cases[n-1].High = seg.hi.String()
			continue
		}
		cases = append(cases, SwitchIntCase{
			Low:    seg.lo.String(),
			High:   seg.hi.String(),
			Target: seg.target,
		})
	}
	if len(cases) == 0 && defaultTarget >= 0 {
		return defaultTarget, totalCov, totalMiss, maxChildDepth, anyUncov, false
	}

	id := b.internNode(SwitchNode{
		Kind:          SwitchNodeIntRange,
		Path:          col.Path,
		IntCases:      cases,
		DefaultTarget: defaultTarget,
	})
	return id, totalCov, totalMiss, maxChildDepth + 1, anyUncov, false
}

func isAdjacentInterval(prevHiRaw string, nextLo *big.Int) bool {
	prevHi, ok := new(big.Int).SetString(prevHiRaw, 10)
	if !ok {
		return false
	}
	return new(big.Int).Add(prevHi, bigOne).Cmp(nextLo) == 0
}

func (b *dagBuilder) splitClosedCtor(col activeCol, colIdx int, restCols []activeCol, rows []activeRow) (int, *big.Int, *big.Int, int, bool, bool) {
	var cases []SwitchCtorCase
	totalCov := big.NewInt(0)
	totalMiss := big.NewInt(0)
	allFin := true
	maxChildDepth := 0
	anyUncov := false

	for _, v := range col.Col.Variants {
		if v.Impossible {
			continue
		}
		subs := variantSubCols(v)
		arity := len(subs)
		tup := isTupleVariant(col.Col, v)
		subCols := make([]activeCol, arity+len(restCols))
		subPaths := make([]SwitchPath, arity)
		for fi := 0; fi < arity; fi++ {
			sp := col.Path.child(fi)
			subPaths[fi] = sp
			subCols[fi] = activeCol{Path: sp, Col: subs[fi]}
		}
		copy(subCols[arity:], restCols)

		specRows := specializeVariantRows(rows, colIdx, v.Name, tup, arity)
		childID, cov, miss, d, u, lim := b.compile(subCols, specRows)
		if lim {
			return -1, nil, nil, 0, false, true
		}
		if cov == nil || miss == nil {
			allFin = false
		} else if allFin {
			totalCov.Add(totalCov, cov)
			totalMiss.Add(totalMiss, miss)
		}
		if d > maxChildDepth {
			maxChildDepth = d
		}
		if u {
			anyUncov = true
		}
		cases = append(cases, SwitchCtorCase{
			Ctor:    v.Name,
			IsTuple: tup,
			Arity:   arity,
			SubCols: subPaths,
			Target:  childID,
		})
	}

	if !allFin {
		totalCov = nil
		totalMiss = nil
	}
	if len(cases) == 0 {
		id := b.internNode(SwitchNode{Kind: SwitchNodeLeaf, ArmIndex: -1, DefaultTarget: -1})
		return id, big.NewInt(0), big.NewInt(0), 1, false, false
	}

	allSame := true
	firstTarget := cases[0].Target
	for _, c := range cases[1:] {
		if c.Target != firstTarget {
			allSame = false
			break
		}
	}
	if allSame && !rowUsesSubBindings(rows, colIdx) {
		return firstTarget, totalCov, totalMiss, maxChildDepth, anyUncov, false
	}

	id := b.internNode(SwitchNode{
		Kind:          SwitchNodeCtor,
		Path:          col.Path,
		CtorCases:     cases,
		DefaultTarget: -1,
	})
	return id, totalCov, totalMiss, maxChildDepth + 1, anyUncov, false
}

func (b *dagBuilder) splitOpen(cols []activeCol, colIdx int, restCols []activeCol, rows []activeRow) (int, *big.Int, *big.Int, int, bool, bool) {
	col := cols[colIdx]
	switch pat := rows[0].Patterns[colIdx].(type) {
	case *spec.ContainsPat:
		matchRows := specializeContainsMatchRows(rows, colIdx, pat.SetName)
		missRows := specializeContainsMissRows(rows, colIdx, pat.SetName)
		mID, _, _, mDepth, mUncov, lim := b.compile(cols, matchRows)
		if lim {
			return -1, nil, nil, 0, false, true
		}
		missID, _, _, missDepth, missUncov, lim := b.compile(cols, missRows)
		if lim {
			return -1, nil, nil, 0, false, true
		}
		uncov := mUncov || missUncov
		if mID == missID {
			return mID, nil, nil, max(mDepth, missDepth), uncov, false
		}
		id := b.internNode(SwitchNode{
			Kind:          SwitchNodeContains,
			Path:          col.Path,
			SetName:       pat.SetName,
			MatchTarget:   mID,
			MissTarget:    missID,
			DefaultTarget: -1,
		})
		return id, nil, nil, max(mDepth, missDepth) + 1, uncov, false

	case *spec.LitPat:
		switch pat.Expr.(type) {
		case *spec.IntLitExpr:
			return b.splitIntIntervals(col, colIdx, restCols, rows, nil, nil, false)
		case *spec.StringLitExpr:
			return b.splitOpenString(cols, colIdx, restCols, rows)
		case *spec.BoolLitExpr:
			return b.splitBool(col, colIdx, restCols, rows)
		default:
			defRows := wildOnlyRows(rows, colIdx)
			id, _, _, d, u, lim := b.compile(restCols, defRows)
			return id, nil, nil, d, u, lim
		}

	case *spec.RangePat:
		return b.splitIntIntervals(col, colIdx, restCols, rows, nil, nil, false)

	case *spec.CtorPat, *spec.TuplePat:
		return b.splitOpenCtor(col, colIdx, restCols, rows)

	default:
		defRows := wildOnlyRows(rows, colIdx)
		id, _, _, d, u, lim := b.compile(restCols, defRows)
		return id, nil, nil, d, u, lim
	}
}

func (b *dagBuilder) splitOpenString(cols []activeCol, colIdx int, restCols []activeCol, rows []activeRow) (int, *big.Int, *big.Int, int, bool, bool) {
	col := cols[colIdx]
	seen := make(map[string]bool)
	var vals []string
	for _, r := range rows {
		if lp, ok := r.Patterns[colIdx].(*spec.LitPat); ok {
			if sl, ok := lp.Expr.(*spec.StringLitExpr); ok && !seen[sl.Value] {
				seen[sl.Value] = true
				vals = append(vals, sl.Value)
			}
		}
	}

	var cases []SwitchStringCase
	maxDepth := 0
	anyUncov := false

	for _, s := range vals {
		subRows, keepCol := specializeOpenStringRows(rows, colIdx, s)
		nextCols := restCols
		if keepCol {
			nextCols = cols
		}
		tid, _, _, d, u, lim := b.compile(nextCols, subRows)
		if lim {
			return -1, nil, nil, 0, false, true
		}
		if d > maxDepth {
			maxDepth = d
		}
		if u {
			anyUncov = true
		}
		cases = append(cases, SwitchStringCase{Value: s, Target: tid})
	}

	defRows, keepCol := specializeOpenStringDefaultRows(rows, colIdx)
	nextCols := restCols
	if keepCol {
		nextCols = cols
	}
	defID, _, _, defDepth, defUncov, lim := b.compile(nextCols, defRows)
	if lim {
		return -1, nil, nil, 0, false, true
	}
	if defDepth > maxDepth {
		maxDepth = defDepth
	}
	if defUncov {
		anyUncov = true
	}

	// Filter out StringCases that resolve identically to DefaultTarget when no ContainsPat interference.
	filtered := cases[:0]
	for _, c := range cases {
		if c.Target != defID {
			filtered = append(filtered, c)
		}
	}
	if len(filtered) == 0 {
		return defID, nil, nil, maxDepth, anyUncov, false
	}
	id := b.internNode(SwitchNode{
		Kind:          SwitchNodeStringEq,
		Path:          col.Path,
		StringCases:   filtered,
		DefaultTarget: defID,
	})
	return id, nil, nil, maxDepth + 1, anyUncov, false
}

func (b *dagBuilder) splitOpenCtor(col activeCol, colIdx int, restCols []activeCol, rows []activeRow) (int, *big.Int, *big.Int, int, bool, bool) {
	type ctorKey struct {
		name    string
		isTuple bool
		arity   int
	}
	var keys []ctorKey
	seen := make(map[ctorKey]bool)
	for _, r := range rows {
		switch p := r.Patterns[colIdx].(type) {
		case *spec.CtorPat:
			k := ctorKey{name: p.Name, arity: len(p.Args)}
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		case *spec.TuplePat:
			k := ctorKey{isTuple: true, arity: len(p.Elems)}
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}

	var cases []SwitchCtorCase
	maxDepth := 0
	anyUncov := false
	for _, k := range keys {
		subCols := make([]activeCol, k.arity+len(restCols))
		subPaths := make([]SwitchPath, k.arity)
		for fi := 0; fi < k.arity; fi++ {
			sp := col.Path.child(fi)
			subPaths[fi] = sp
			subCols[fi] = activeCol{Path: sp, Col: spec.CoverageColumn{IsOpen: true}}
		}
		copy(subCols[k.arity:], restCols)
		specRows := specializeVariantRows(rows, colIdx, k.name, k.isTuple, k.arity)
		tid, _, _, d, u, lim := b.compile(subCols, specRows)
		if lim {
			return -1, nil, nil, 0, false, true
		}
		if d > maxDepth {
			maxDepth = d
		}
		if u {
			anyUncov = true
		}
		cases = append(cases, SwitchCtorCase{
			Ctor:    k.name,
			IsTuple: k.isTuple,
			Arity:   k.arity,
			SubCols: subPaths,
			Target:  tid,
		})
	}

	defRows := wildOnlyRows(rows, colIdx)
	defID, _, _, defDepth, defUncov, lim := b.compile(restCols, defRows)
	if lim {
		return -1, nil, nil, 0, false, true
	}
	if defDepth > maxDepth {
		maxDepth = defDepth
	}
	if defUncov {
		anyUncov = true
	}
	id := b.internNode(SwitchNode{
		Kind:          SwitchNodeCtor,
		Path:          col.Path,
		CtorCases:     cases,
		DefaultTarget: defID,
	})
	return id, nil, nil, maxDepth + 1, anyUncov, false
}

// --- Row specialization helpers ---

func rowAllWildOrVar(pats []spec.Pattern) bool {
	for _, p := range pats {
		if !isWildOrVar(p) {
			return false
		}
	}
	return true
}

func rowUsesSubBindings(rows []activeRow, colIdx int) bool {
	for _, r := range rows {
		switch p := r.Patterns[colIdx].(type) {
		case *spec.CtorPat:
			for _, a := range p.Args {
				if !isWildOrVar(a) {
					return true
				}
			}
		case *spec.TuplePat:
			for _, a := range p.Elems {
				if !isWildOrVar(a) {
					return true
				}
			}
		}
	}
	return false
}

func removeActiveCol(cols []activeCol, colIdx int) []activeCol {
	out := make([]activeCol, 0, len(cols)-1)
	out = append(out, cols[:colIdx]...)
	out = append(out, cols[colIdx+1:]...)
	return out
}

func removePatCol(pats []spec.Pattern, colIdx int) []spec.Pattern {
	out := make([]spec.Pattern, 0, len(pats)-1)
	out = append(out, pats[:colIdx]...)
	out = append(out, pats[colIdx+1:]...)
	return out
}

func specializeBoolRows(rows []activeRow, colIdx int, val bool) []activeRow {
	var out []activeRow
	for _, r := range rows {
		if isWildOrVar(r.Patterns[colIdx]) {
			out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: removePatCol(r.Patterns, colIdx), Guarded: r.Guarded})
			continue
		}
		if lp, ok := r.Patterns[colIdx].(*spec.LitPat); ok {
			if bl, ok := lp.Expr.(*spec.BoolLitExpr); ok && bl.Value == val {
				out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: removePatCol(r.Patterns, colIdx), Guarded: r.Guarded})
			}
		}
	}
	return out
}

func specializeIntIntervalRows(rows []activeRow, colIdx int, lo, hi *big.Int) []activeRow {
	var out []activeRow
	for _, r := range rows {
		if isWildOrVar(r.Patterns[colIdx]) {
			out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: removePatCol(r.Patterns, colIdx), Guarded: r.Guarded})
			continue
		}
		a, b, ok := patternIntRange(r.Patterns[colIdx])
		if ok && a.Cmp(lo) <= 0 && b.Cmp(hi) >= 0 {
			out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: removePatCol(r.Patterns, colIdx), Guarded: r.Guarded})
		}
	}
	return out
}

func specializeVariantRows(rows []activeRow, colIdx int, ctorName string, isTuple bool, arity int) []activeRow {
	var out []activeRow
	for _, r := range rows {
		subs, ok := matchVariantHead(r.Patterns[colIdx], ctorName, isTuple, arity)
		if !ok {
			continue
		}
		rest := removePatCol(r.Patterns, colIdx)
		out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: prependPats(subs, rest), Guarded: r.Guarded})
	}
	return out
}

func specializeContainsMatchRows(rows []activeRow, colIdx int, setName string) []activeRow {
	out := make([]activeRow, len(rows))
	for i, r := range rows {
		pats := make([]spec.Pattern, len(r.Patterns))
		copy(pats, r.Patterns)
		if cp, ok := pats[colIdx].(*spec.ContainsPat); ok && cp.SetName == setName {
			pats[colIdx] = &spec.WildPat{}
		}
		out[i] = activeRow{ArmIndex: r.ArmIndex, Patterns: pats, Guarded: r.Guarded}
	}
	return out
}

func specializeContainsMissRows(rows []activeRow, colIdx int, setName string) []activeRow {
	var out []activeRow
	for _, r := range rows {
		if cp, ok := r.Patterns[colIdx].(*spec.ContainsPat); ok && cp.SetName == setName {
			continue
		}
		out = append(out, r)
	}
	return out
}

func specializeOpenStringRows(rows []activeRow, colIdx int, val string) ([]activeRow, bool) {
	hasContains := false
	for _, r := range rows {
		if _, ok := r.Patterns[colIdx].(*spec.ContainsPat); ok {
			hasContains = true
			break
		}
	}
	var out []activeRow
	for _, r := range rows {
		p := r.Patterns[colIdx]
		matchedWild := false
		keepContains := false
		if isWildOrVar(p) {
			matchedWild = true
		} else if lp, ok := p.(*spec.LitPat); ok {
			if sl, ok := lp.Expr.(*spec.StringLitExpr); ok && sl.Value == val {
				matchedWild = true
			}
		} else if _, ok := p.(*spec.ContainsPat); ok {
			keepContains = true
		}
		if !matchedWild && !keepContains {
			continue
		}
		if !hasContains {
			out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: removePatCol(r.Patterns, colIdx), Guarded: r.Guarded})
			continue
		}
		pats := make([]spec.Pattern, len(r.Patterns))
		copy(pats, r.Patterns)
		if matchedWild {
			pats[colIdx] = &spec.WildPat{}
		}
		out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: pats, Guarded: r.Guarded})
	}
	return out, hasContains
}

func specializeOpenStringDefaultRows(rows []activeRow, colIdx int) ([]activeRow, bool) {
	hasContains := false
	for _, r := range rows {
		if _, ok := r.Patterns[colIdx].(*spec.ContainsPat); ok {
			hasContains = true
			break
		}
	}
	var out []activeRow
	for _, r := range rows {
		if lp, ok := r.Patterns[colIdx].(*spec.LitPat); ok {
			if _, okS := lp.Expr.(*spec.StringLitExpr); okS {
				continue
			}
		}
		if !isWildOrVar(r.Patterns[colIdx]) && !hasContains {
			continue
		}
		if !hasContains {
			out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: removePatCol(r.Patterns, colIdx), Guarded: r.Guarded})
		} else {
			out = append(out, r)
		}
	}
	return out, hasContains
}

func wildOnlyRows(rows []activeRow, colIdx int) []activeRow {
	var out []activeRow
	for _, r := range rows {
		if isWildOrVar(r.Patterns[colIdx]) {
			out = append(out, activeRow{ArmIndex: r.ArmIndex, Patterns: removePatCol(r.Patterns, colIdx), Guarded: r.Guarded})
		}
	}
	return out
}

func activeRowSetSignature(rows []activeRow) string {
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(r.ArmIndex))
	}
	return b.String()
}

func matrixMemoKey(cols []activeCol, rows []activeRow) string {
	var b strings.Builder
	for i, c := range cols {
		if i > 0 {
			b.WriteByte(';')
		}
		b.WriteString(c.Path.String())
		b.WriteByte(':')
		appendColKey(&b, c.Col)
	}
	b.WriteByte('|')
	for i, r := range rows {
		if i > 0 {
			b.WriteByte('/')
		}
		b.WriteString(strconv.Itoa(r.ArmIndex))
		if r.Guarded {
			b.WriteByte('g')
		}
		for _, p := range r.Patterns {
			b.WriteByte('#')
			appendPatKey(&b, p)
		}
	}
	return b.String()
}

func appendColKey(b *strings.Builder, c spec.CoverageColumn) {
	switch {
	case c.IsBool:
		b.WriteByte('B')
	case c.HasRange:
		b.WriteByte('R')
		if c.RangeLow != nil {
			b.WriteString(c.RangeLow.String())
		}
		b.WriteString("..")
		if c.RangeHigh != nil {
			b.WriteString(c.RangeHigh.String())
		}
	case isColOpen(c):
		b.WriteByte('O')
	default:
		b.WriteString("V(")
		for i, v := range c.Variants {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(v.Name)
			if v.Impossible {
				b.WriteByte('!')
			}
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(v.Arity))
		}
		b.WriteByte(')')
	}
}

func appendPatKey(b *strings.Builder, p spec.Pattern) {
	if isWildOrVar(p) {
		b.WriteByte('_')
		return
	}
	switch x := p.(type) {
	case *spec.LitPat:
		switch e := x.Expr.(type) {
		case *spec.BoolLitExpr:
			if e.Value {
				b.WriteString("b1")
			} else {
				b.WriteString("b0")
			}
		case *spec.IntLitExpr:
			b.WriteByte('i')
			if iv, ok := parsePatInt(e); ok {
				b.WriteString(iv.String())
			} else {
				b.WriteString(e.Raw)
			}
		case *spec.StringLitExpr:
			b.WriteByte('s')
			b.WriteString(strconv.Quote(e.Value))
		default:
			b.WriteString("l?")
		}
	case *spec.RangePat:
		b.WriteByte('r')
		if lo, ok := parsePatExprInt(x.Low); ok {
			b.WriteString(lo.String())
		}
		b.WriteString("..")
		if hi, ok := parsePatExprInt(x.High); ok {
			b.WriteString(hi.String())
		}
	case *spec.CtorPat:
		b.WriteByte('c')
		b.WriteString(x.Name)
		b.WriteByte('(')
		for i, a := range x.Args {
			if i > 0 {
				b.WriteByte(',')
			}
			appendPatKey(b, a)
		}
		b.WriteByte(')')
	case *spec.TuplePat:
		b.WriteString("t(")
		for i, e := range x.Elems {
			if i > 0 {
				b.WriteByte(',')
			}
			appendPatKey(b, e)
		}
		b.WriteByte(')')
	case *spec.ContainsPat:
		b.WriteByte('?')
		b.WriteString(x.SetName)
	default:
		b.WriteByte('x')
	}
}

func uniqueSortedBigs(pts []*big.Int) []*big.Int {
	sort.Slice(pts, func(i, j int) bool { return pts[i].Cmp(pts[j]) < 0 })
	uniq := pts[:0]
	for _, p := range pts {
		if len(uniq) == 0 || uniq[len(uniq)-1].Cmp(p) != 0 {
			uniq = append(uniq, p)
		}
	}
	return uniq
}

func addOptBig(a, b *big.Int) *big.Int {
	if a == nil || b == nil {
		return nil
	}
	return new(big.Int).Add(a, b)
}

func colsCardinalityBig(cols []activeCol) (*big.Int, bool) {
	prod := big.NewInt(1)
	for _, c := range cols {
		card, fin := colCardinalityBig(c.Col)
		if !fin {
			return nil, false
		}
		if card.Sign() == 0 {
			return big.NewInt(0), true
		}
		prod.Mul(prod, card)
	}
	return prod, true
}

func colCardinalityBig(c spec.CoverageColumn) (*big.Int, bool) {
	if c.IsBool {
		return big.NewInt(2), true
	}
	if c.HasRange {
		if c.RangeLow == nil || c.RangeHigh == nil || c.RangeHigh.Cmp(c.RangeLow) < 0 {
			return big.NewInt(0), true
		}
		diff := new(big.Int).Sub(c.RangeHigh, c.RangeLow)
		return diff.Add(diff, bigOne), true
	}
	if isColOpen(c) {
		return nil, false
	}
	total := big.NewInt(0)
	allFin := true
	for _, v := range c.Variants {
		if v.Impossible {
			continue
		}
		subs := variantSubCols(v)
		prod := big.NewInt(1)
		subFin := true
		empty := false
		for _, sc := range subs {
			card, fin := colCardinalityBig(sc)
			if !fin {
				subFin = false
				continue
			}
			if card.Sign() == 0 {
				empty = true
				break
			}
			prod.Mul(prod, card)
		}
		if empty {
			continue
		}
		if !subFin {
			allFin = false
			continue
		}
		total.Add(total, prod)
	}
	if total.Sign() == 0 && allFin {
		return total, true
	}
	if !allFin {
		return nil, false
	}
	return total, true
}

func buildSwitchColumns(cols []spec.CoverageColumn) []SwitchColumn {
	out := make([]SwitchColumn, len(cols))
	for i, c := range cols {
		sc := SwitchColumn{Name: c.Name, IsOpen: isColOpen(c)}
		switch {
		case c.IsBool:
			sc.Kind = SwitchColBool
		case c.HasRange:
			sc.Kind = SwitchColInt
			if c.RangeLow != nil {
				sc.Low = c.RangeLow.String()
			}
			if c.RangeHigh != nil {
				sc.High = c.RangeHigh.String()
			}
		case !sc.IsOpen:
			sc.Kind = SwitchColCtor
			for _, v := range c.Variants {
				if !v.Impossible {
					sc.Ctors = append(sc.Ctors, v.Name)
				}
			}
		default:
			sc.Kind = SwitchColOpen
		}
		out[i] = sc
	}
	return out
}

// --- DAG witness extraction ---

type pathBinding struct {
	kind     uint8 // 0=unconstrained/default, 1=bool, 2=int, 3=ctor, 4=string
	bVal     bool
	iLo      *big.Int
	iHi      *big.Int
	ctor     string
	isTuple  bool
	subCols  []spec.CoverageColumn
	subPaths []string
	sVal     string
}

func collectDAGWitnesses(dag *SwitchDAG, rootCols []spec.CoverageColumn, limit int) []string {
	if dag == nil || dag.Root < 0 || dag.Root >= len(dag.Nodes) || limit <= 0 {
		return nil
	}
	hasUncov := make([]bool, len(dag.Nodes))
	// Reverse post-order is topological (children precede parents in b.nodes).
	for i := 0; i < len(dag.Nodes); i++ {
		n := dag.Nodes[i]
		switch n.Kind {
		case SwitchNodeLeaf:
			hasUncov[i] = n.ArmIndex < 0
		case SwitchNodeGuard:
			hasUncov[i] = n.FailTarget >= 0 && hasUncov[n.FailTarget]
		case SwitchNodeBool:
			hasUncov[i] = (n.FalseTarget >= 0 && hasUncov[n.FalseTarget]) || (n.TrueTarget >= 0 && hasUncov[n.TrueTarget])
		case SwitchNodeIntRange:
			if n.DefaultTarget >= 0 && hasUncov[n.DefaultTarget] {
				hasUncov[i] = true
			} else {
				for _, ic := range n.IntCases {
					if ic.Target >= 0 && hasUncov[ic.Target] {
						hasUncov[i] = true
						break
					}
				}
			}
		case SwitchNodeCtor:
			if n.DefaultTarget >= 0 && hasUncov[n.DefaultTarget] {
				hasUncov[i] = true
			} else {
				for _, cc := range n.CtorCases {
					if cc.Target >= 0 && hasUncov[cc.Target] {
						hasUncov[i] = true
						break
					}
				}
			}
		case SwitchNodeStringEq:
			if n.DefaultTarget >= 0 && hasUncov[n.DefaultTarget] {
				hasUncov[i] = true
			} else {
				for _, sc := range n.StringCases {
					if sc.Target >= 0 && hasUncov[sc.Target] {
						hasUncov[i] = true
						break
					}
				}
			}
		case SwitchNodeContains:
			hasUncov[i] = (n.MissTarget >= 0 && hasUncov[n.MissTarget]) || (n.MatchTarget >= 0 && hasUncov[n.MatchTarget])
		}
	}

	var out []string
	bindings := make(map[string]pathBinding)
	colMap := make(map[string]spec.CoverageColumn, len(rootCols))
	for i, c := range rootCols {
		colMap[strconv.Itoa(i)] = c
	}

	var dfs func(nodeID int)
	dfs = func(nodeID int) {
		if len(out) >= limit || nodeID < 0 || !hasUncov[nodeID] {
			return
		}
		n := dag.Nodes[nodeID]
		switch n.Kind {
		case SwitchNodeLeaf:
			if n.ArmIndex < 0 {
				vals := instantiateWitnesses(rootCols, bindings, colMap, limit-len(out))
				for _, v := range vals {
					if len(out) >= limit {
						break
					}
					if len(v) == 1 {
						out = append(out, v[0])
					} else {
						out = append(out, "("+strings.Join(v, ", ")+")")
					}
				}
			}

		case SwitchNodeGuard:
			dfs(n.FailTarget)

		case SwitchNodeContains:
			if n.MissTarget >= 0 && hasUncov[n.MissTarget] {
				dfs(n.MissTarget)
			} else {
				dfs(n.MatchTarget)
			}

		case SwitchNodeBool:
			pk := n.Path.String()
			for _, b := range []struct {
				val    bool
				target int
			}{{false, n.FalseTarget}, {true, n.TrueTarget}} {
				if len(out) >= limit {
					break
				}
				if b.target >= 0 && hasUncov[b.target] {
					bindings[pk] = pathBinding{kind: 1, bVal: b.val}
					dfs(b.target)
					delete(bindings, pk)
				}
			}

		case SwitchNodeIntRange:
			pk := n.Path.String()
			col, hasCol := colMap[pk]
			type intBranch struct {
				lo, hi *big.Int
				target int
			}
			var branches []intBranch
			for _, ic := range n.IntCases {
				lo, ok1 := new(big.Int).SetString(ic.Low, 10)
				hi, ok2 := new(big.Int).SetString(ic.High, 10)
				if ok1 && ok2 {
					branches = append(branches, intBranch{lo: lo, hi: hi, target: ic.Target})
				}
			}
			if n.DefaultTarget >= 0 && hasUncov[n.DefaultTarget] {
				gaps := intComplementGaps(col, hasCol, n.IntCases)
				for _, g := range gaps {
					branches = append(branches, intBranch{lo: g[0], hi: g[1], target: n.DefaultTarget})
				}
			}
			sort.Slice(branches, func(i, j int) bool { return branches[i].lo.Cmp(branches[j].lo) < 0 })
			for _, br := range branches {
				if len(out) >= limit {
					break
				}
				if br.target >= 0 && hasUncov[br.target] {
					bindings[pk] = pathBinding{kind: 2, iLo: br.lo, iHi: br.hi}
					dfs(br.target)
					delete(bindings, pk)
				}
			}

		case SwitchNodeCtor:
			pk := n.Path.String()
			col := colMap[pk]
			for _, cc := range n.CtorCases {
				if len(out) >= limit {
					break
				}
				if cc.Target < 0 || !hasUncov[cc.Target] {
					continue
				}
				subCols := findVariantSubCols(col, cc.Ctor, cc.Arity)
				subKeys := make([]string, cc.Arity)
				for fi := 0; fi < cc.Arity; fi++ {
					sp := n.Path.child(fi).String()
					if fi < len(cc.SubCols) {
						sp = cc.SubCols[fi].String()
					}
					subKeys[fi] = sp
					colMap[sp] = subCols[fi]
				}
				bindings[pk] = pathBinding{
					kind: 3, ctor: cc.Ctor, isTuple: cc.IsTuple,
					subCols: subCols, subPaths: subKeys,
				}
				dfs(cc.Target)
				delete(bindings, pk)
				for _, sp := range subKeys {
					delete(colMap, sp)
				}
			}
			if len(out) < limit && n.DefaultTarget >= 0 && hasUncov[n.DefaultTarget] {
				dfs(n.DefaultTarget)
			}

		case SwitchNodeStringEq:
			pk := n.Path.String()
			if n.DefaultTarget >= 0 && hasUncov[n.DefaultTarget] {
				sample := "_"
				if col, ok := colMap[pk]; ok && col.Name != "" {
					sample = "<" + col.Name + ">"
				}
				bindings[pk] = pathBinding{kind: 4, sVal: sample}
				dfs(n.DefaultTarget)
				delete(bindings, pk)
			}
		}
	}

	dfs(dag.Root)
	return out
}

func intComplementGaps(col spec.CoverageColumn, hasCol bool, cases []SwitchIntCase) [][2]*big.Int {
	type span struct{ lo, hi *big.Int }
	var covered []span
	for _, ic := range cases {
		lo, ok1 := new(big.Int).SetString(ic.Low, 10)
		hi, ok2 := new(big.Int).SetString(ic.High, 10)
		if ok1 && ok2 {
			covered = append(covered, span{lo: lo, hi: hi})
		}
	}
	sort.Slice(covered, func(i, j int) bool { return covered[i].lo.Cmp(covered[j].lo) < 0 })

	var gaps [][2]*big.Int
	if hasCol && col.HasRange && col.RangeLow != nil && col.RangeHigh != nil {
		cur := new(big.Int).Set(col.RangeLow)
		for _, c := range covered {
			if c.lo.Cmp(cur) > 0 {
				gaps = append(gaps, [2]*big.Int{new(big.Int).Set(cur), new(big.Int).Sub(c.lo, bigOne)})
			}
			next := new(big.Int).Add(c.hi, bigOne)
			if next.Cmp(cur) > 0 {
				cur = next
			}
		}
		if cur.Cmp(col.RangeHigh) <= 0 {
			gaps = append(gaps, [2]*big.Int{cur, new(big.Int).Set(col.RangeHigh)})
		}
		return gaps
	}
	// Open integer column: pick representative gap value(s) outside covered spans.
	if len(covered) == 0 {
		return [][2]*big.Int{{big.NewInt(0), big.NewInt(0)}}
	}
	for i := 0; i+1 < len(covered); i++ {
		next := new(big.Int).Add(covered[i].hi, bigOne)
		if next.Cmp(covered[i+1].lo) < 0 {
			gaps = append(gaps, [2]*big.Int{next, new(big.Int).Sub(covered[i+1].lo, bigOne)})
		}
	}
	candLow := new(big.Int).Sub(covered[0].lo, bigOne)
	if candLow.Sign() >= 0 {
		gaps = append(gaps, [2]*big.Int{candLow, candLow})
	} else {
		candHigh := new(big.Int).Add(covered[len(covered)-1].hi, bigOne)
		gaps = append(gaps, [2]*big.Int{candHigh, candHigh})
	}
	return gaps
}

func findVariantSubCols(col spec.CoverageColumn, ctor string, arity int) []spec.CoverageColumn {
	for _, v := range col.Variants {
		if !v.Impossible && v.Name == ctor && len(variantSubCols(v)) == arity {
			return variantSubCols(v)
		}
	}
	out := make([]spec.CoverageColumn, arity)
	for i := range out {
		out[i] = spec.CoverageColumn{IsOpen: true}
	}
	return out
}

func cartesianWitnessCombos(subOpts [][]string, limit int) [][]string {
	if limit <= 0 {
		return nil
	}
	combos := [][]string{{}}
	for _, opts := range subOpts {
		var next [][]string
		for _, pref := range combos {
			for _, o := range opts {
				r := make([]string, len(pref)+1)
				copy(r, pref)
				r[len(pref)] = o
				next = append(next, r)
				if len(next) >= limit {
					break
				}
			}
			if len(next) >= limit {
				break
			}
		}
		combos = next
	}
	return combos
}

func instantiateWitnesses(rootCols []spec.CoverageColumn, bindings map[string]pathBinding, colMap map[string]spec.CoverageColumn, limit int) [][]string {
	if limit <= 0 {
		return nil
	}
	colWitnesses := make([][]string, len(rootCols))
	for i, c := range rootCols {
		colWitnesses[i] = samplePathWitnesses(strconv.Itoa(i), c, bindings, limit)
		if len(colWitnesses[i]) == 0 {
			return nil
		}
	}
	return cartesianWitnessCombos(colWitnesses, limit)
}

func samplePathWitnesses(path string, col spec.CoverageColumn, bindings map[string]pathBinding, limit int) []string {
	if limit <= 0 {
		return nil
	}
	if b, ok := bindings[path]; ok {
		switch b.kind {
		case 1:
			if b.bVal {
				return []string{"true"}
			}
			return []string{"false"}
		case 2:
			var out []string
			cur := new(big.Int).Set(b.iLo)
			for i := 0; i < limit && cur.Cmp(b.iHi) <= 0; i++ {
				out = append(out, cur.String())
				cur.Add(cur, bigOne)
			}
			return out
		case 3:
			if len(b.subPaths) == 0 {
				return []string{formatCtorWitness(b.ctor, b.isTuple, nil)}
			}
			subOpts := make([][]string, len(b.subPaths))
			for i, sp := range b.subPaths {
				subOpts[i] = samplePathWitnesses(sp, b.subCols[i], bindings, limit)
				if len(subOpts[i]) == 0 {
					return nil
				}
			}
			combos := cartesianWitnessCombos(subOpts, limit)
			out := make([]string, len(combos))
			for i, c := range combos {
				out[i] = formatCtorWitness(b.ctor, b.isTuple, c)
			}
			return out
		case 4:
			return []string{b.sVal}
		}
	}

	// Path wasn't split along this branch (wildcard): enumerate representative values.
	switch {
	case col.IsBool:
		if limit == 1 {
			return []string{"false"}
		}
		return []string{"false", "true"}
	case col.HasRange:
		if col.RangeLow == nil || col.RangeHigh == nil || col.RangeHigh.Cmp(col.RangeLow) < 0 {
			return nil
		}
		var out []string
		cur := new(big.Int).Set(col.RangeLow)
		for i := 0; i < limit && cur.Cmp(col.RangeHigh) <= 0; i++ {
			out = append(out, cur.String())
			cur.Add(cur, bigOne)
		}
		return out
	case !isColOpen(col):
		var out []string
		for _, v := range col.Variants {
			if v.Impossible {
				continue
			}
			tup := isTupleVariant(col, v)
			subs := variantSubCols(v)
			if len(subs) == 0 {
				out = append(out, formatCtorWitness(v.Name, tup, nil))
				if len(out) >= limit {
					break
				}
				continue
			}
			subOpts := make([][]string, len(subs))
			possible := true
			for si, sc := range subs {
				subOpts[si] = samplePathWitnesses("", sc, nil, limit-len(out))
				if len(subOpts[si]) == 0 {
					possible = false
					break
				}
			}
			if !possible {
				continue
			}
			for _, c := range cartesianWitnessCombos(subOpts, limit-len(out)) {
				out = append(out, formatCtorWitness(v.Name, tup, c))
				if len(out) >= limit {
					break
				}
			}
			if len(out) >= limit {
				break
			}
		}
		return out
	default:
		if col.Name != "" {
			return []string{"<" + col.Name + ">"}
		}
		return []string{"_"}
	}
}

// --- Shared pattern utilities ---

func rowSpan(r spec.CoverageRow, fallback spec.Span) spec.Span {
	if !r.Span.IsZero() {
		return r.Span
	}
	return fallback
}

func isColOpen(c spec.CoverageColumn) bool {
	return c.IsOpen || (!c.IsBool && !c.HasRange && len(c.Variants) == 0)
}

func variantSubCols(v spec.CoverageVariant) []spec.CoverageColumn {
	if len(v.SubColumns) >= v.Arity {
		return v.SubColumns
	}
	out := make([]spec.CoverageColumn, v.Arity)
	copy(out, v.SubColumns)
	for i := len(v.SubColumns); i < v.Arity; i++ {
		out[i] = spec.CoverageColumn{IsOpen: true}
	}
	return out
}

func isTupleVariant(col spec.CoverageColumn, v spec.CoverageVariant) bool {
	if v.Name == "" || v.Name == "()" {
		return true
	}
	if v.Name == "Tuple" || v.Name == "tuple" {
		live := 0
		for _, cv := range col.Variants {
			if !cv.Impossible {
				live++
			}
		}
		return live == 1
	}
	return false
}

func isWildOrVar(p spec.Pattern) bool {
	if p == nil {
		return true
	}
	switch p.(type) {
	case *spec.WildPat, *spec.VarPat:
		return true
	default:
		return false
	}
}

func makeWilds(n int) []spec.Pattern {
	if n == 0 {
		return nil
	}
	w := make([]spec.Pattern, n)
	for i := range w {
		w[i] = &spec.WildPat{}
	}
	return w
}

func prependPats(head []spec.Pattern, tail []spec.Pattern) []spec.Pattern {
	out := make([]spec.Pattern, len(head)+len(tail))
	copy(out, head)
	copy(out[len(head):], tail)
	return out
}

func formatCtorWitness(name string, isTuple bool, args []string) string {
	if len(args) == 0 {
		if isTuple {
			return "()"
		}
		return name
	}
	if isTuple {
		return "(" + strings.Join(args, ", ") + ")"
	}
	return fmt.Sprintf("%s(%s)", name, strings.Join(args, ", "))
}

func matchVariantHead(p spec.Pattern, ctorName string, isTuple bool, arity int) ([]spec.Pattern, bool) {
	if isWildOrVar(p) {
		return makeWilds(arity), true
	}
	switch pat := p.(type) {
	case *spec.CtorPat:
		if pat.Name == ctorName && len(pat.Args) == arity {
			return pat.Args, true
		}
	case *spec.TuplePat:
		if isTuple && len(pat.Elems) == arity {
			return pat.Elems, true
		}
	}
	return nil, false
}

func patternIntRange(p spec.Pattern) (*big.Int, *big.Int, bool) {
	switch pat := p.(type) {
	case *spec.LitPat:
		if il, ok := pat.Expr.(*spec.IntLitExpr); ok {
			if v, ok := parsePatInt(il); ok {
				return v, v, true
			}
		}
	case *spec.RangePat:
		a, ok1 := parsePatExprInt(pat.Low)
		b, ok2 := parsePatExprInt(pat.High)
		if ok1 && ok2 && a.Cmp(b) <= 0 {
			return a, b, true
		}
	}
	return nil, nil, false
}

func parsePatExprInt(e spec.Expr) (*big.Int, bool) {
	if il, ok := e.(*spec.IntLitExpr); ok {
		return parsePatInt(il)
	}
	return nil, false
}

func parsePatInt(e *spec.IntLitExpr) (*big.Int, bool) {
	if e == nil {
		return nil, false
	}
	v, _, diag := ParseUnitLiteral(e.Raw, e.Suffix, e.Span)
	if diag != nil {
		return nil, false
	}
	return v, true
}
