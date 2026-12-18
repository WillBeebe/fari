package bounds

import (
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const maxCoverageWitnesses = 16

// CheckCoverage checks pattern matrix exhaustiveness (F4-COVER), shadowing (F4-SHADOW),
// and finite enumeration cap (F4-LIMIT).
// For fully finite domains it computes exact tuple counts and enforces MaxFiniteEnum.
// For mixed closed+open or open domains it uses Maranget-style recursive pattern matrix
// specialization bounded by MaxProofStepsAndSplits.
func (p *Prover) CheckCoverage(cols []spec.CoverageColumn, rows []spec.CoverageRow, prof spec.Profile, span spec.Span) (spec.CoverageResult, []*spec.Diag) {
	return CheckCoverage(cols, rows, prof, span)
}

// CheckCoverage is the standalone form of Prover.CheckCoverage.
func CheckCoverage(cols []spec.CoverageColumn, rows []spec.CoverageRow, prof spec.Profile, span spec.Span) (spec.CoverageResult, []*spec.Diag) {
	maxEnum := prof.MaxFiniteEnum
	if maxEnum <= 0 {
		maxEnum = spec.DefaultMaxFiniteEnum
	}
	maxSplits := prof.MaxProofStepsAndSplits
	if maxSplits <= 0 {
		maxSplits = spec.DefaultMaxProofStepsAndSplits
	}

	if len(cols) == 0 {
		return spec.CoverageResult{Exhaustive: true}, nil
	}

	hasOpen := false
	for _, c := range cols {
		if colHasOpen(c) {
			hasOpen = true
			break
		}
	}

	if hasOpen {
		return checkCoverageMatrix(cols, rows, maxSplits, span)
	}

	// All columns are finite: compute exact cardinality and enforce MaxFiniteEnum.
	total := 1
	for _, c := range cols {
		card, ok := colCardinality(c, maxEnum)
		if !ok {
			return spec.CoverageResult{}, []*spec.Diag{
				spec.NewDiag(spec.ErrLimit, span,
					"finite pattern domain exceeds MaxFiniteEnum (%d)", maxEnum),
			}
		}
		if card == 0 {
			total = 0
			break
		}
		if total > maxEnum/card {
			return spec.CoverageResult{}, []*spec.Diag{
				spec.NewDiag(spec.ErrLimit, span,
					"finite pattern domain product exceeds MaxFiniteEnum (%d)", maxEnum),
			}
		}
		total *= card
	}

	// If domain is empty (e.g. all GADT variants impossible), trivially exhaustive;
	// every row is unreachable/shadowed.
	if total == 0 {
		res := spec.CoverageResult{Exhaustive: true}
		var diags []*spec.Diag
		for i, r := range rows {
			res.ShadowedRows = append(res.ShadowedRows, i)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, rowSpan(r, span),
				"match arm %d is unreachable (empty scrutinee domain)", i))
		}
		return res, diags
	}

	// Enumerate concrete domain values per column.
	colVals := make([][]concreteVal, len(cols))
	for i, c := range cols {
		colVals[i] = enumColumn(c)
	}

	// Evaluate every tuple against rows.
	rowReached := make([]bool, len(rows))
	covered := 0
	missing := 0
	var witnesses []string

	tuple := make([]concreteVal, len(cols))
	var walk func(colIdx int)
	walk = func(colIdx int) {
		if colIdx == len(cols) {
			matchedUnguarded := false
			for ri, r := range rows {
				mk := rowMatchKind(r.Patterns, tuple)
				if mk == matchNone {
					continue
				}
				rowReached[ri] = true
				if mk == matchDefinite && !r.Guarded {
					matchedUnguarded = true
					break
				}
			}
			if matchedUnguarded {
				covered++
			} else {
				missing++
				if len(witnesses) < maxCoverageWitnesses {
					witnesses = append(witnesses, formatTuple(tuple))
				}
			}
			return
		}
		for _, v := range colVals[colIdx] {
			tuple[colIdx] = v
			walk(colIdx + 1)
		}
	}
	walk(0)

	// Also mark duplicate ContainsPat rows that are structurally subsumed by an earlier
	// unguarded ContainsPat row on the same tuple positions.
	for i, r := range rows {
		if !rowReached[i] || len(r.Patterns) != len(cols) {
			continue
		}
		if rowContainsPat(r.Patterns) {
			for j := 0; j < i; j++ {
				if rows[j].Guarded || len(rows[j].Patterns) != len(cols) {
					continue
				}
				if rowStructurallySubsumes(rows[j].Patterns, r.Patterns) {
					rowReached[i] = false
					break
				}
			}
		}
	}

	res := spec.CoverageResult{
		Exhaustive:   missing == 0,
		TotalTuples:  total,
		Covered:      covered,
		MissingCount: missing,
		Witnesses:    witnesses,
	}

	var diags []*spec.Diag
	if missing > 0 {
		d := spec.NewDiag(spec.ErrCover, span,
			"non-exhaustive match: %d of %d cases uncovered", missing, total)
		if len(witnesses) > 0 {
			d.WithWitness(strings.Join(witnesses, "; "))
		}
		diags = append(diags, d)
	}
	for i, r := range rows {
		if !rowReached[i] {
			res.ShadowedRows = append(res.ShadowedRows, i)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, rowSpan(r, span),
				"match arm %d is unreachable (shadowed by earlier arms)", i))
		}
	}

	return res, diags
}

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

func colHasOpen(c spec.CoverageColumn) bool {
	if isColOpen(c) {
		return true
	}
	for _, v := range c.Variants {
		if v.Impossible {
			continue
		}
		for _, sc := range variantSubCols(v) {
			if colHasOpen(sc) {
				return true
			}
		}
	}
	return false
}

// concreteVal is a ground value in a finite scrutinee domain.
type concreteVal struct {
	kind    uint8 // 0=bool, 1=int, 2=ctor
	bVal    bool
	iVal    *big.Int
	ctor    string
	isTuple bool
	subVals []concreteVal
}

func (v concreteVal) String() string {
	switch v.kind {
	case 0:
		if v.bVal {
			return "true"
		}
		return "false"
	case 1:
		return v.iVal.String()
	case 2:
		if len(v.subVals) == 0 {
			if v.isTuple {
				return "()"
			}
			return v.ctor
		}
		parts := make([]string, len(v.subVals))
		for i, sv := range v.subVals {
			parts[i] = sv.String()
		}
		if v.isTuple {
			return "(" + strings.Join(parts, ", ") + ")"
		}
		return fmt.Sprintf("%s(%s)", v.ctor, strings.Join(parts, ", "))
	default:
		return "_"
	}
}

func formatTuple(vals []concreteVal) string {
	if len(vals) == 1 {
		return vals[0].String()
	}
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = v.String()
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func colCardinality(c spec.CoverageColumn, maxEnum int) (int, bool) {
	if c.IsBool {
		return 2, true
	}
	if c.HasRange {
		if c.RangeLow == nil || c.RangeHigh == nil || c.RangeHigh.Cmp(c.RangeLow) < 0 {
			return 0, true
		}
		diff := new(big.Int).Sub(c.RangeHigh, c.RangeLow)
		diff.Add(diff, bigOne)
		if !diff.IsInt64() || diff.Int64() > int64(maxEnum) {
			return 0, false
		}
		return int(diff.Int64()), true
	}
	total := 0
	for _, v := range c.Variants {
		if v.Impossible {
			continue
		}
		prod := 1
		for _, sc := range variantSubCols(v) {
			sub, ok := colCardinality(sc, maxEnum)
			if !ok {
				return 0, false
			}
			if sub == 0 {
				prod = 0
				break
			}
			if prod > maxEnum/sub {
				return 0, false
			}
			prod *= sub
		}
		total += prod
		if total > maxEnum {
			return 0, false
		}
	}
	return total, true
}

func enumColumn(c spec.CoverageColumn) []concreteVal {
	if c.IsBool {
		return []concreteVal{
			{kind: 0, bVal: false},
			{kind: 0, bVal: true},
		}
	}
	if c.HasRange {
		var out []concreteVal
		cur := new(big.Int).Set(c.RangeLow)
		for cur.Cmp(c.RangeHigh) <= 0 {
			out = append(out, concreteVal{kind: 1, iVal: new(big.Int).Set(cur)})
			cur.Add(cur, bigOne)
		}
		return out
	}
	var out []concreteVal
	for _, v := range c.Variants {
		if v.Impossible {
			continue
		}
		tup := isTupleVariant(c, v)
		subs := variantSubCols(v)
		if len(subs) == 0 {
			out = append(out, concreteVal{kind: 2, ctor: v.Name, isTuple: tup})
			continue
		}
		subLists := make([][]concreteVal, len(subs))
		for i, sc := range subs {
			subLists[i] = enumColumn(sc)
		}
		buf := make([]concreteVal, len(subs))
		var walk func(idx int)
		walk = func(idx int) {
			if idx == len(subLists) {
				cp := make([]concreteVal, len(buf))
				copy(cp, buf)
				out = append(out, concreteVal{kind: 2, ctor: v.Name, isTuple: tup, subVals: cp})
				return
			}
			for _, sv := range subLists[idx] {
				buf[idx] = sv
				walk(idx + 1)
			}
		}
		walk(0)
	}
	return out
}

type matchKind uint8

const (
	matchNone matchKind = iota
	matchMaybe
	matchDefinite
)

func rowMatchKind(pats []spec.Pattern, tuple []concreteVal) matchKind {
	if len(pats) != len(tuple) {
		return matchNone
	}
	res := matchDefinite
	for i, p := range pats {
		mk := patMatchKind(p, tuple[i])
		if mk == matchNone {
			return matchNone
		}
		if mk == matchMaybe {
			res = matchMaybe
		}
	}
	return res
}

func patMatchKind(p spec.Pattern, v concreteVal) matchKind {
	if p == nil {
		return matchDefinite
	}
	switch pat := p.(type) {
	case *spec.WildPat, *spec.VarPat:
		return matchDefinite
	case *spec.LitPat:
		switch e := pat.Expr.(type) {
		case *spec.BoolLitExpr:
			if v.kind == 0 && v.bVal == e.Value {
				return matchDefinite
			}
		case *spec.IntLitExpr:
			if v.kind == 1 {
				if iv, ok := parsePatInt(e); ok && v.iVal.Cmp(iv) == 0 {
					return matchDefinite
				}
			}
		}
		return matchNone
	case *spec.RangePat:
		if v.kind != 1 {
			return matchNone
		}
		lo, ok1 := parsePatExprInt(pat.Low)
		hi, ok2 := parsePatExprInt(pat.High)
		if ok1 && ok2 && lo.Cmp(hi) <= 0 && v.iVal.Cmp(lo) >= 0 && v.iVal.Cmp(hi) <= 0 {
			return matchDefinite
		}
		return matchNone
	case *spec.CtorPat:
		if v.kind != 2 || v.ctor != pat.Name || len(pat.Args) != len(v.subVals) {
			return matchNone
		}
		res := matchDefinite
		for i, a := range pat.Args {
			mk := patMatchKind(a, v.subVals[i])
			if mk == matchNone {
				return matchNone
			}
			if mk == matchMaybe {
				res = matchMaybe
			}
		}
		return res
	case *spec.TuplePat:
		if v.kind != 2 || !v.isTuple || len(pat.Elems) != len(v.subVals) {
			return matchNone
		}
		res := matchDefinite
		for i, a := range pat.Elems {
			mk := patMatchKind(a, v.subVals[i])
			if mk == matchNone {
				return matchNone
			}
			if mk == matchMaybe {
				res = matchMaybe
			}
		}
		return res
	case *spec.ContainsPat:
		// contains may match when reached, but never guarantees coverage without a fallback arm.
		return matchMaybe
	default:
		return matchNone
	}
}

func rowContainsPat(pats []spec.Pattern) bool {
	for _, p := range pats {
		if patHasContains(p) {
			return true
		}
	}
	return false
}

func patHasContains(p spec.Pattern) bool {
	switch pat := p.(type) {
	case *spec.ContainsPat:
		return true
	case *spec.CtorPat:
		for _, a := range pat.Args {
			if patHasContains(a) {
				return true
			}
		}
	case *spec.TuplePat:
		for _, e := range pat.Elems {
			if patHasContains(e) {
				return true
			}
		}
	}
	return false
}

func rowStructurallySubsumes(a, b []spec.Pattern) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !patStructurallySubsumes(a[i], b[i]) {
			return false
		}
	}
	return true
}

func patStructurallySubsumes(a, b spec.Pattern) bool {
	if isWildOrVar(a) {
		return true
	}
	switch pa := a.(type) {
	case *spec.LitPat:
		pb, ok := b.(*spec.LitPat)
		return ok && litExprEqual(pa.Expr, pb.Expr)
	case *spec.RangePat:
		loA, okA1 := parsePatExprInt(pa.Low)
		hiA, okA2 := parsePatExprInt(pa.High)
		if !okA1 || !okA2 || loA.Cmp(hiA) > 0 {
			return false
		}
		switch pb := b.(type) {
		case *spec.RangePat:
			loB, okB1 := parsePatExprInt(pb.Low)
			hiB, okB2 := parsePatExprInt(pb.High)
			return okB1 && okB2 && loB.Cmp(hiB) <= 0 && loA.Cmp(loB) <= 0 && hiA.Cmp(hiB) >= 0
		case *spec.LitPat:
			if il, ok := pb.Expr.(*spec.IntLitExpr); ok {
				if v, ok := parsePatInt(il); ok {
					return loA.Cmp(v) <= 0 && hiA.Cmp(v) >= 0
				}
			}
		}
	case *spec.CtorPat:
		pb, ok := b.(*spec.CtorPat)
		if !ok || pa.Name != pb.Name || len(pa.Args) != len(pb.Args) {
			return false
		}
		return rowStructurallySubsumes(pa.Args, pb.Args)
	case *spec.TuplePat:
		pb, ok := b.(*spec.TuplePat)
		if !ok || len(pa.Elems) != len(pb.Elems) {
			return false
		}
		return rowStructurallySubsumes(pa.Elems, pb.Elems)
	case *spec.ContainsPat:
		pb, ok := b.(*spec.ContainsPat)
		return ok && pa.SetName == pb.SetName
	}
	return false
}

// --- Maranget-style recursive pattern matrix specialization ---

func checkCoverageMatrix(cols []spec.CoverageColumn, rows []spec.CoverageRow, maxSplits int, span spec.Span) (spec.CoverageResult, []*spec.Diag) {
	budget := maxSplits
	var matrix [][]spec.Pattern
	var shadowed []int
	var diags []*spec.Diag

	for i, r := range rows {
		if len(r.Patterns) != len(cols) {
			shadowed = append(shadowed, i)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, rowSpan(r, span),
				"match arm %d is unreachable (pattern arity %d does not match %d scrutinees)",
				i, len(r.Patterns), len(cols)))
			continue
		}
		w, limitHit := usefulWitnesses(matrix, r.Patterns, cols, 1, &budget)
		if limitHit {
			return spec.CoverageResult{}, []*spec.Diag{
				spec.NewDiag(spec.ErrLimit, span,
					"pattern coverage analysis exceeded MaxProofStepsAndSplits (%d)", maxSplits),
			}
		}
		if len(w) == 0 {
			shadowed = append(shadowed, i)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, rowSpan(r, span),
				"match arm %d is unreachable (shadowed by earlier arms)", i))
		}
		if !r.Guarded {
			matrix = append(matrix, r.Patterns)
		}
	}

	// Check exhaustiveness by testing usefulness of the all-wildcard vector.
	wildVec := makeWilds(len(cols))
	rawWitnesses, limitHit := usefulWitnesses(matrix, wildVec, cols, maxCoverageWitnesses, &budget)
	if limitHit {
		return spec.CoverageResult{}, []*spec.Diag{
			spec.NewDiag(spec.ErrLimit, span,
				"pattern coverage analysis exceeded MaxProofStepsAndSplits (%d)", maxSplits),
		}
	}

	witnesses := make([]string, len(rawWitnesses))
	for i, rw := range rawWitnesses {
		if len(rw) == 1 {
			witnesses[i] = rw[0]
		} else {
			witnesses[i] = "(" + strings.Join(rw, ", ") + ")"
		}
	}

	res := spec.CoverageResult{
		Exhaustive:   len(witnesses) == 0,
		MissingCount: len(witnesses),
		Witnesses:    witnesses,
		ShadowedRows: shadowed,
	}
	if !res.Exhaustive {
		d := spec.NewDiag(spec.ErrCover, span,
			"non-exhaustive match: missing case(s)").
			WithWitness(strings.Join(witnesses, "; "))
		diags = append(diags, d)
	}
	return res, diags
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

func prependCols(head []spec.CoverageColumn, tail []spec.CoverageColumn) []spec.CoverageColumn {
	out := make([]spec.CoverageColumn, len(head)+len(tail))
	copy(out, head)
	copy(out[len(head):], tail)
	return out
}

func prependWitness(head string, tails [][]string) [][]string {
	out := make([][]string, len(tails))
	for i, t := range tails {
		row := make([]string, 1+len(t))
		row[0] = head
		copy(row[1:], t)
		out[i] = row
	}
	return out
}

// usefulWitnesses computes up to `limit` concrete witness vectors matching q
// that are NOT matched by any row in matrix P, under column domains cols.
func usefulWitnesses(matrix [][]spec.Pattern, q []spec.Pattern, cols []spec.CoverageColumn, limit int, budget *int) ([][]string, bool) {
	if limit <= 0 {
		return nil, false
	}
	*budget--
	if *budget < 0 {
		return nil, true
	}
	if len(cols) == 0 {
		if len(matrix) == 0 {
			return [][]string{{}}, false
		}
		return nil, false
	}

	col := cols[0]
	restCols := cols[1:]
	qp := q[0]
	restQ := q[1:]

	// Closed boolean domain.
	if col.IsBool {
		if cp, ok := qp.(*spec.ContainsPat); ok {
			subM := specializeContains(matrix, cp.SetName)
			w, lim := usefulWitnesses(subM, restQ, restCols, 1, budget)
			if lim {
				return nil, true
			}
			if len(w) == 0 {
				return nil, false
			}
			qp = &spec.WildPat{}
		}
		var vals []bool
		if isWildOrVar(qp) {
			vals = []bool{false, true}
		} else if lp, ok := qp.(*spec.LitPat); ok {
			if bl, ok := lp.Expr.(*spec.BoolLitExpr); ok {
				vals = []bool{bl.Value}
			}
		}
		var out [][]string
		for _, b := range vals {
			subM := specializeBool(matrix, b)
			ws, lim := usefulWitnesses(subM, restQ, restCols, limit-len(out), budget)
			if lim {
				return nil, true
			}
			label := "false"
			if b {
				label = "true"
			}
			out = append(out, prependWitness(label, ws)...)
			if len(out) >= limit {
				break
			}
		}
		return out, false
	}

	// Bounded integer range domain.
	if col.HasRange {
		if col.RangeLow == nil || col.RangeHigh == nil || col.RangeHigh.Cmp(col.RangeLow) < 0 {
			return nil, false
		}
		if cp, ok := qp.(*spec.ContainsPat); ok {
			subM := specializeContains(matrix, cp.SetName)
			w, lim := usefulWitnesses(subM, restQ, restCols, 1, budget)
			if lim {
				return nil, true
			}
			if len(w) == 0 {
				return nil, false
			}
			qp = &spec.WildPat{}
		}
		qLo, qHi, ok := clampPatternRange(qp, col.RangeLow, col.RangeHigh)
		if !ok {
			return nil, false
		}
		return usefulOverIntInterval(matrix, restQ, restCols, qLo, qHi, limit, budget)
	}

	// Closed constructor / GADT / tuple domain.
	if !isColOpen(col) {
		if cp, ok := qp.(*spec.ContainsPat); ok {
			subM := specializeContains(matrix, cp.SetName)
			w, lim := usefulWitnesses(subM, restQ, restCols, 1, budget)
			if lim {
				return nil, true
			}
			if len(w) == 0 {
				return nil, false
			}
			qp = &spec.WildPat{}
		}
		var out [][]string
		for _, v := range col.Variants {
			if v.Impossible {
				continue
			}
			subs := variantSubCols(v)
			arity := len(subs)
			tup := isTupleVariant(col, v)
			qSubs, ok := matchVariantHead(qp, v.Name, tup, arity)
			if !ok {
				continue
			}
			subM := specializeVariant(matrix, v.Name, tup, arity)
			subQ := prependPats(qSubs, restQ)
			subCols := prependCols(subs, restCols)
			ws, lim := usefulWitnesses(subM, subQ, subCols, limit-len(out), budget)
			if lim {
				return nil, true
			}
			for _, w := range ws {
				head := formatCtorWitness(v.Name, tup, w[:arity])
				row := make([]string, 1+len(restCols))
				row[0] = head
				copy(row[1:], w[arity:])
				out = append(out, row)
			}
			if len(out) >= limit {
				break
			}
		}
		return out, false
	}

	// Open (infinite) domain.
	switch pat := qp.(type) {
	case nil, *spec.WildPat, *spec.VarPat:
		defM := defaultMatrix(matrix)
		ws, lim := usefulWitnesses(defM, restQ, restCols, limit, budget)
		if lim {
			return nil, true
		}
		head := "_"
		if col.Name != "" {
			head = "<" + col.Name + ">"
		}
		return prependWitness(head, ws), false

	case *spec.ContainsPat:
		subM := specializeContains(matrix, pat.SetName)
		ws, lim := usefulWitnesses(subM, restQ, restCols, limit, budget)
		if lim {
			return nil, true
		}
		return prependWitness(fmt.Sprintf("contains(%s)", pat.SetName), ws), false

	case *spec.LitPat:
		switch e := pat.Expr.(type) {
		case *spec.IntLitExpr:
			iv, ok := parsePatInt(e)
			if !ok {
				return nil, false
			}
			return usefulOverIntInterval(matrix, restQ, restCols, iv, iv, limit, budget)
		case *spec.BoolLitExpr:
			subM := specializeBool(matrix, e.Value)
			ws, lim := usefulWitnesses(subM, restQ, restCols, limit, budget)
			if lim {
				return nil, true
			}
			label := "false"
			if e.Value {
				label = "true"
			}
			return prependWitness(label, ws), false
		case *spec.StringLitExpr:
			subM := specializeString(matrix, e.Value)
			ws, lim := usefulWitnesses(subM, restQ, restCols, limit, budget)
			if lim {
				return nil, true
			}
			return prependWitness(fmt.Sprintf("%q", e.Value), ws), false
		default:
			return nil, false
		}

	case *spec.RangePat:
		lo, ok1 := parsePatExprInt(pat.Low)
		hi, ok2 := parsePatExprInt(pat.High)
		if !ok1 || !ok2 || lo.Cmp(hi) > 0 {
			return nil, false
		}
		return usefulOverIntInterval(matrix, restQ, restCols, lo, hi, limit, budget)

	case *spec.CtorPat:
		arity := len(pat.Args)
		subM := specializeVariant(matrix, pat.Name, false, arity)
		subCols := make([]spec.CoverageColumn, arity)
		for i := range subCols {
			subCols[i] = spec.CoverageColumn{IsOpen: true}
		}
		ws, lim := usefulWitnesses(subM, prependPats(pat.Args, restQ), prependCols(subCols, restCols), limit, budget)
		if lim {
			return nil, true
		}
		var out [][]string
		for _, w := range ws {
			head := formatCtorWitness(pat.Name, false, w[:arity])
			row := make([]string, 1+len(restCols))
			row[0] = head
			copy(row[1:], w[arity:])
			out = append(out, row)
		}
		return out, false

	case *spec.TuplePat:
		arity := len(pat.Elems)
		subM := specializeVariant(matrix, "", true, arity)
		subCols := make([]spec.CoverageColumn, arity)
		for i := range subCols {
			subCols[i] = spec.CoverageColumn{IsOpen: true}
		}
		ws, lim := usefulWitnesses(subM, prependPats(pat.Elems, restQ), prependCols(subCols, restCols), limit, budget)
		if lim {
			return nil, true
		}
		var out [][]string
		for _, w := range ws {
			head := formatCtorWitness("", true, w[:arity])
			row := make([]string, 1+len(restCols))
			row[0] = head
			copy(row[1:], w[arity:])
			out = append(out, row)
		}
		return out, false

	default:
		return nil, false
	}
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

func specializeVariant(matrix [][]spec.Pattern, ctorName string, isTuple bool, arity int) [][]spec.Pattern {
	var out [][]spec.Pattern
	for _, r := range matrix {
		if subs, ok := matchVariantHead(r[0], ctorName, isTuple, arity); ok {
			out = append(out, prependPats(subs, r[1:]))
		}
	}
	return out
}

func specializeBool(matrix [][]spec.Pattern, val bool) [][]spec.Pattern {
	var out [][]spec.Pattern
	for _, r := range matrix {
		if isWildOrVar(r[0]) {
			out = append(out, r[1:])
			continue
		}
		if lp, ok := r[0].(*spec.LitPat); ok {
			if bl, ok := lp.Expr.(*spec.BoolLitExpr); ok && bl.Value == val {
				out = append(out, r[1:])
			}
		}
	}
	return out
}

func specializeString(matrix [][]spec.Pattern, val string) [][]spec.Pattern {
	var out [][]spec.Pattern
	for _, r := range matrix {
		if isWildOrVar(r[0]) {
			out = append(out, r[1:])
			continue
		}
		if lp, ok := r[0].(*spec.LitPat); ok {
			if sl, ok := lp.Expr.(*spec.StringLitExpr); ok && sl.Value == val {
				out = append(out, r[1:])
			}
		}
	}
	return out
}

func specializeContains(matrix [][]spec.Pattern, setName string) [][]spec.Pattern {
	var out [][]spec.Pattern
	for _, r := range matrix {
		if isWildOrVar(r[0]) {
			out = append(out, r[1:])
			continue
		}
		if cp, ok := r[0].(*spec.ContainsPat); ok && cp.SetName == setName {
			out = append(out, r[1:])
		}
	}
	return out
}

func defaultMatrix(matrix [][]spec.Pattern) [][]spec.Pattern {
	var out [][]spec.Pattern
	for _, r := range matrix {
		if isWildOrVar(r[0]) {
			out = append(out, r[1:])
		}
	}
	return out
}

func clampPatternRange(p spec.Pattern, domLo, domHi *big.Int) (*big.Int, *big.Int, bool) {
	if isWildOrVar(p) {
		return new(big.Int).Set(domLo), new(big.Int).Set(domHi), true
	}
	var lo, hi *big.Int
	switch pat := p.(type) {
	case *spec.LitPat:
		il, ok := pat.Expr.(*spec.IntLitExpr)
		if !ok {
			return nil, nil, false
		}
		v, ok := parsePatInt(il)
		if !ok {
			return nil, nil, false
		}
		lo, hi = v, v
	case *spec.RangePat:
		a, ok1 := parsePatExprInt(pat.Low)
		b, ok2 := parsePatExprInt(pat.High)
		if !ok1 || !ok2 || a.Cmp(b) > 0 {
			return nil, nil, false
		}
		lo, hi = a, b
	default:
		return nil, nil, false
	}
	if lo.Cmp(domLo) < 0 {
		lo = new(big.Int).Set(domLo)
	}
	if hi.Cmp(domHi) > 0 {
		hi = new(big.Int).Set(domHi)
	}
	if lo.Cmp(hi) > 0 {
		return nil, nil, false
	}
	return lo, hi, true
}

func usefulOverIntInterval(matrix [][]spec.Pattern, restQ []spec.Pattern, restCols []spec.CoverageColumn, qLo, qHi *big.Int, limit int, budget *int) ([][]string, bool) {
	endExcl := new(big.Int).Add(qHi, bigOne)
	pts := []*big.Int{new(big.Int).Set(qLo), endExcl}
	for _, r := range matrix {
		a, b, ok := patternIntRange(r[0])
		if !ok || b.Cmp(qLo) < 0 || a.Cmp(qHi) > 0 {
			continue
		}
		if a.Cmp(qLo) > 0 && a.Cmp(endExcl) < 0 {
			pts = append(pts, new(big.Int).Set(a))
		}
		bNext := new(big.Int).Add(b, bigOne)
		if bNext.Cmp(qLo) > 0 && bNext.Cmp(endExcl) < 0 {
			pts = append(pts, bNext)
		}
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].Cmp(pts[j]) < 0 })
	uniq := pts[:0]
	for _, p := range pts {
		if len(uniq) == 0 || uniq[len(uniq)-1].Cmp(p) != 0 {
			uniq = append(uniq, p)
		}
	}

	var out [][]string
	for i := 0; i+1 < len(uniq); i++ {
		s := uniq[i]
		e := new(big.Int).Sub(uniq[i+1], bigOne)
		var subM [][]spec.Pattern
		for _, r := range matrix {
			if isWildOrVar(r[0]) {
				subM = append(subM, r[1:])
				continue
			}
			a, b, ok := patternIntRange(r[0])
			if ok && a.Cmp(s) <= 0 && b.Cmp(e) >= 0 {
				subM = append(subM, r[1:])
			}
		}
		ws, lim := usefulWitnesses(subM, restQ, restCols, limit-len(out), budget)
		if lim {
			return nil, true
		}
		out = append(out, prependWitness(s.String(), ws)...)
		if len(out) >= limit {
			break
		}
	}
	return out, false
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

func litExprEqual(a, b spec.Expr) bool {
	switch ea := a.(type) {
	case *spec.BoolLitExpr:
		eb, ok := b.(*spec.BoolLitExpr)
		return ok && ea.Value == eb.Value
	case *spec.IntLitExpr:
		eb, ok := b.(*spec.IntLitExpr)
		if !ok {
			return false
		}
		va, ok1 := parsePatInt(ea)
		vb, ok2 := parsePatInt(eb)
		return ok1 && ok2 && va.Cmp(vb) == 0
	case *spec.StringLitExpr:
		eb, ok := b.(*spec.StringLitExpr)
		return ok && ea.Value == eb.Value
	}
	return false
}
