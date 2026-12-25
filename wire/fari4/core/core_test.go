package core

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// --- Clean standalone test fakes implementing all 5 spec.CheckerDeps interfaces ---

func testDeps() spec.CheckerDeps {
	return spec.CheckerDeps{
		Bounds:   &fakeBounds{},
		Uses:     &fakeUses{},
		Sessions: &fakeSessions{},
		Codecs:   &fakeCodecs{},
		Cost:     &fakeCost{},
	}
}

type fakeBounds struct{}

func (f *fakeBounds) Prove(premises []spec.Constraint, goal spec.Constraint, prof spec.Profile, span spec.Span) (spec.ProofCert, bool, *spec.Diag) {
	if len(premises) > prof.MaxConstraintsPerBody && prof.MaxConstraintsPerBody > 0 {
		return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span, "constraint cap exceeded")
	}
	if fakeEntails(premises, goal) {
		digest, _ := spec.ComputePremiseDigest(premises, goal)
		cert := spec.ProofCert{
			Premises:      append([]spec.Constraint(nil), premises...),
			Goal:          goal,
			PremiseDigest: digest,
			Steps: []spec.ProofStep{
				{Rule: spec.RuleInterval, Conclusion: goal},
			},
			StepCount: 1,
		}
		return cert, true, nil
	}
	return spec.ProofCert{}, false, spec.NewDiag(spec.ErrBound, span, "bound proof failed: %s", goal).
		WithConstraint(goal.String()).
		WithWitness("counterexample: vars=0")
}

func (f *fakeBounds) VerifyProof(cert spec.ProofCert, prof spec.Profile) *spec.Diag {
	want, err := spec.ComputePremiseDigest(cert.Premises, cert.Goal)
	if err != nil || cert.PremiseDigest != want {
		return spec.NewDiag(spec.ErrProof, spec.Span{}, "proof digest mismatch")
	}
	if len(cert.Steps) == 0 {
		return spec.NewDiag(spec.ErrProof, spec.Span{}, "empty proof derivation")
	}
	if !fakeEntails(cert.Premises, cert.Goal) {
		return spec.NewDiag(spec.ErrProof, spec.Span{}, "proof replay failed: premises do not entail %s", cert.Goal)
	}
	return nil
}

// fakeEntails solves affine bounds, equalities (including transitive eq substitution),
// and constant arithmetic for standalone core tests.
func fakeEntails(premises []spec.Constraint, goal spec.Constraint) bool {
	if goal.Tag == spec.ConTrue {
		return true
	}
	// Collect variable equalities & constant bounds from premises.
	eqs := map[string]spec.NatExpr{}
	lower := map[string]*big.Int{}
	upper := map[string]*big.Int{}
	// Also record symbolic inequalities (a <= b represented as diff = b - a >= 0).
	nonnegDiffs := map[string]bool{}

	recordBound := func(v string, val *big.Int, isLower bool) {
		if isLower {
			if cur, ok := lower[v]; !ok || val.Cmp(cur) > 0 {
				lower[v] = new(big.Int).Set(val)
			}
		} else {
			if cur, ok := upper[v]; !ok || val.Cmp(cur) < 0 {
				upper[v] = new(big.Int).Set(val)
			}
		}
	}

	// Build equivalence classes for var == var and var == expr.
	for _, p := range premises {
		switch p.Tag {
		case spec.ConEq:
			if v, ok := singleVar(p.Left); ok {
				eqs[v] = p.Right
			}
			if v, ok := singleVar(p.Right); ok {
				if _, exists := eqs[v]; !exists {
					eqs[v] = p.Left
				}
			}
		}
	}
	// Transitive closure on simple substitutions.
	subst := func(n spec.NatExpr) spec.NatExpr {
		cur := n
		for i := 0; i < 8; i++ {
			next := cur.Subst(eqs)
			if next.Equal(cur) {
				break
			}
			cur = next
		}
		return cur
	}

	// Collect all inequalities after applying equalities.
	for _, p := range premises {
		switch p.Tag {
		case spec.ConEq:
			l := subst(p.Left)
			r := subst(p.Right)
			if v, ok := singleVar(l); ok {
				if c, okC := r.IsConst(); okC {
					recordBound(v, c, true)
					recordBound(v, c, false)
				}
			}
			if v, ok := singleVar(r); ok {
				if c, okC := l.IsConst(); okC {
					recordBound(v, c, true)
					recordBound(v, c, false)
				}
			}
		case spec.ConLeq:
			l := subst(p.Left)
			r := subst(p.Right)
			diff := r.Sub(l)
			nonnegDiffs[diff.String()] = true
			if v, ok := singleVar(l); ok {
				if c, okC := r.IsConst(); okC {
					recordBound(v, c, false)
				}
			}
			if v, ok := singleVar(r); ok {
				if c, okC := l.IsConst(); okC {
					recordBound(v, c, true)
				}
			}
		}
	}

	// Evaluate goal after substituting equalities.
	switch goal.Tag {
	case spec.ConEq:
		gl := subst(goal.Left)
		gr := subst(goal.Right)
		if gl.Equal(gr) {
			return true
		}
		// Check direct match in premises (symmetric).
		for _, p := range premises {
			if p.Tag == spec.ConEq &&
				((p.Left.Equal(goal.Left) && p.Right.Equal(goal.Right)) ||
					(p.Left.Equal(goal.Right) && p.Right.Equal(goal.Left))) {
				return true
			}
		}
		return false

	case spec.ConLeq:
		gl := subst(goal.Left)
		gr := subst(goal.Right)
		diff := gr.Sub(gl)
		if c, ok := diff.IsConst(); ok {
			return c.Sign() >= 0
		}
		if nonnegDiffs[diff.String()] {
			return true
		}
		// Check interval lower bound of diff = gr - gl using known variable bounds (all Nats >= 0).
		minVal := new(big.Int)
		if diff.Const != nil {
			minVal.Set(diff.Const)
		}
		bounded := true
		for _, term := range diff.Terms {
			if term.Coeff.Sign() > 0 {
				lb := big.NewInt(0)
				if b, ok := lower[term.Var]; ok && b.Cmp(lb) > 0 {
					lb = b
				}
				minVal.Add(minVal, new(big.Int).Mul(term.Coeff, lb))
			} else {
				ub, ok := upper[term.Var]
				if !ok {
					bounded = false
					break
				}
				minVal.Add(minVal, new(big.Int).Mul(term.Coeff, ub))
			}
		}
		if bounded && minVal.Sign() >= 0 {
			return true
		}
		return false
	}
	return false
}

func singleVar(n spec.NatExpr) (string, bool) {
	if len(n.Terms) == 1 && n.Terms[0].Coeff.Cmp(big.NewInt(1)) == 0 && (n.Const == nil || n.Const.Sign() == 0) {
		return n.Terms[0].Var, true
	}
	return "", false
}

func (f *fakeBounds) CheckCoverage(cols []spec.CoverageColumn, rows []spec.CoverageRow, prof spec.Profile, span spec.Span) (spec.CoverageResult, []*spec.Diag) {
	// Enumerate finite domains; open domains need an unguarded wildcard/var row.
	hasOpen := false
	for _, col := range cols {
		if col.IsOpen {
			hasOpen = true
			break
		}
	}
	if hasOpen {
		hasWild := false
		for _, row := range rows {
			if row.Guarded {
				continue
			}
			allWild := true
			for _, p := range row.Patterns {
				if _, okW := p.(*spec.WildPat); !okW {
					if _, okV := p.(*spec.VarPat); !okV {
						allWild = false
						break
					}
				}
			}
			if allWild {
				hasWild = true
				break
			}
		}
		if !hasWild {
			return spec.CoverageResult{Exhaustive: false, MissingCount: 1, Witnesses: []string{"_"}},
				[]*spec.Diag{spec.NewDiag(spec.ErrCover, span, "non-exhaustive match on open domain (wildcard fallback required)")}
		}
		return spec.CoverageResult{Exhaustive: true}, nil
	}

	// Build finite value lists per column.
	colVals := make([][]string, len(cols))
	for i, col := range cols {
		if col.IsBool {
			colVals[i] = []string{"true", "false"}
		} else if len(col.Variants) > 0 {
			for _, v := range col.Variants {
				if v.Impossible {
					continue
				}
				colVals[i] = append(colVals[i], v.Name)
			}
		} else if col.HasRange && col.RangeLow != nil && col.RangeHigh != nil {
			for v := new(big.Int).Set(col.RangeLow); v.Cmp(col.RangeHigh) <= 0; v.Add(v, big.NewInt(1)) {
				colVals[i] = append(colVals[i], v.String())
				if len(colVals[i]) > prof.MaxFiniteEnum {
					return spec.CoverageResult{}, []*spec.Diag{spec.NewDiag(spec.ErrLimit, span, "finite enum cap exceeded")}
				}
			}
		}
	}
	// Cartesian product of tuples.
	tuples := [][]string{{}}
	for _, vals := range colVals {
		var next [][]string
		for _, pref := range tuples {
			for _, v := range vals {
				cp := append(append([]string(nil), pref...), v)
				next = append(next, cp)
			}
		}
		tuples = next
	}

	covered := make([]bool, len(tuples))
	var diags []*spec.Diag
	var shadowed []int
	for _, row := range rows {
		matchedNew := 0
		for ti, tup := range tuples {
			if covered[ti] {
				continue
			}
			if fakeRowMatches(row.Patterns, tup) {
				matchedNew++
				if !row.Guarded {
					covered[ti] = true
				}
			}
		}
		if matchedNew == 0 && len(tuples) > 0 {
			shadowed = append(shadowed, row.Index)
			diags = append(diags, spec.NewDiag(spec.ErrShadow, row.Span, "match arm %d is shadowed/unreachable", row.Index))
		}
	}

	var missing []string
	covCount := 0
	for ti, ok := range covered {
		if ok {
			covCount++
		} else {
			missing = append(missing, strings.Join(tuples[ti], " | "))
		}
	}
	if len(missing) > 0 {
		diags = append(diags, spec.NewDiag(spec.ErrCover, span, "non-exhaustive match: %d missing case(s), e.g. %s", len(missing), missing[0]).
			WithWitness(missing[0]))
	}
	return spec.CoverageResult{
		Exhaustive:   len(missing) == 0,
		TotalTuples:  len(tuples),
		Covered:      covCount,
		MissingCount: len(missing),
		Witnesses:    missing,
		ShadowedRows: shadowed,
	}, diags
}

func fakeRowMatches(pats []spec.Pattern, tup []string) bool {
	if len(pats) != len(tup) {
		return false
	}
	for i, p := range pats {
		switch x := p.(type) {
		case *spec.WildPat, *spec.VarPat:
			continue
		case *spec.CtorPat:
			if x.Name != tup[i] {
				return false
			}
		case *spec.LitPat:
			if b, ok := x.Expr.(*spec.BoolLitExpr); ok {
				if fmt.Sprintf("%v", b.Value) != tup[i] {
					return false
				}
			} else if n, ok := x.Expr.(*spec.IntLitExpr); ok {
				if n.Raw != tup[i] {
					return false
				}
			}
		}
	}
	return true
}

func (f *fakeBounds) ParseUnitLiteral(raw, suffix string, span spec.Span) (*big.Int, spec.Dim, *spec.Diag) {
	v, dim := fallbackParseUnit(raw, suffix)
	return v, dim, nil
}

func (f *fakeBounds) EvalRecursionBound(localCost, branching, depth, fallback, cap uint64) (uint64, bool) {
	return fallbackEvalRecursionBound(localCost, branching, depth, fallback, cap)
}

func (f *fakeBounds) EvalHedgeBound(arms, keep, depth, cap uint64) (uint64, uint64, bool) {
	if depth == 0 {
		return 0, 0, true
	}
	nodes := 1 + keep*(depth-1)
	tickets := nodes * (arms + 1)
	return nodes, tickets, tickets <= cap
}

type fakeUses struct{}

func (f *fakeUses) JoinExits(a, b spec.ExitState, span spec.Span) (spec.ExitState, *spec.Diag) {
	return fallbackJoinExits(a, b, span)
}

func (f *fakeUses) JoinExitMaps(a, b spec.ExitMap, span spec.Span) (spec.ExitMap, []*spec.Diag) {
	out := a.Clone()
	if out == nil && len(b) > 0 {
		out = make(spec.ExitMap, len(b))
	}
	var diags []*spec.Diag
	for k, bs := range b {
		if as, ok := out[k]; ok {
			j, d := fallbackJoinExits(as, bs, span)
			if d != nil {
				diags = append(diags, d)
			}
			out[k] = j
		} else {
			out[k] = bs.Clone()
		}
	}
	return out, diags
}

func (f *fakeUses) CheckDischarged(live map[spec.OriginID]spec.ResourceEntry, allowed map[spec.OriginID]bool, span spec.Span) ([]spec.OriginID, []*spec.Diag) {
	keys := make([]spec.OriginID, 0, len(live))
	for k := range live {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var dropped []spec.OriginID
	var diags []*spec.Diag
	for _, o := range keys {
		e := live[o]
		if e.Consumed || allowed[o] {
			continue
		}
		if e.Discipline == spec.UseLinear {
			diags = append(diags, spec.NewDiag(spec.ErrUse, span, "undischarged linear origin %q (%s)", e.Binding, o))
		} else if e.Discipline == spec.UseAffine {
			dropped = append(dropped, o)
		}
	}
	return dropped, diags
}

func (f *fakeUses) CheckScopeEscape(scope spec.ScopeID, t spec.Type, eff spec.EffectRow, span spec.Span) *spec.Diag {
	if containsStaticName(t, string(scope)) || effMentions(eff, string(scope)) {
		return spec.NewDiag(spec.ErrScope, span, "scope %s escapes in %s", scope, t)
	}
	return nil
}

func (f *fakeUses) CheckFlow(valLbl, pc, sink spec.Label, span spec.Span, reason string) *spec.Diag {
	eff := valLbl.Meet(pc)
	if !eff.FlowsTo(sink) {
		return spec.NewDiag(spec.ErrFlow, span, "flow violation (%s): %s cannot flow to %s", reason, eff, sink)
	}
	return nil
}

func (f *fakeUses) CheckClosureCapture(once bool, captures []spec.ResourceEntry, span spec.Span) *spec.Diag {
	if once {
		return nil
	}
	for _, c := range captures {
		if c.Discipline != spec.UseReusable {
			return spec.NewDiag(spec.ErrUse, span, "reusable Fn closure cannot capture %s %q", c.Discipline, c.Binding)
		}
	}
	return nil
}

func (f *fakeUses) CheckPatchCompose(p1, p2 *spec.TPatch, span spec.Span) (*spec.TPatch, *spec.Diag) {
	if p1.Scope != p2.Scope || p1.To != p2.From {
		return nil, spec.NewDiag(spec.ErrScope, span, "patch mismatch: (%s:%s->%s) vs (%s:%s->%s)",
			p1.Scope, p1.From, p1.To, p2.Scope, p2.From, p2.To)
	}
	return &spec.TPatch{Scope: p1.Scope, From: p1.From, To: p2.To, Elem: p1.Elem}, nil
}

type fakeSessions struct{}

func (f *fakeSessions) CheckActorMesh(req spec.ActorMeshReq, prof spec.Profile) (spec.ActorMeshAdmission, *spec.Diag) {
	var adm spec.ActorMeshAdmission
	for _, threads := range req.Pools {
		adm.Workers += threads
	}
	for _, dep := range req.Deployments {
		adm.Actors += dep.Count
		if dep.Pool == "" {
			adm.Workers += dep.Count * dep.Threads
		}
	}
	pending := map[string]uint64{}
	for k, v := range req.PendingPerRecv {
		pending[k] = v
	}
	adm.TotalTickets = req.CumulativeSent
	for _, s := range req.Sends {
		adm.NewTickets += uint64(len(s.Recipients))
		adm.TotalTickets += uint64(len(s.Recipients))
		for _, r := range s.Recipients {
			pending[r]++
			if pending[r] > adm.MaxOutstanding {
				adm.MaxOutstanding = pending[r]
			}
			if pending[r] > uint64(prof.Wire.MailboxDepth) {
				return adm, spec.NewDiag(spec.ErrBudget, req.Span, "recipient %q outstanding queue %d exceeds %d", r, pending[r], prof.Wire.MailboxDepth)
			}
		}
	}
	if adm.Actors > uint64(prof.Wire.Actors) || adm.Workers > uint64(prof.Wire.Actors) || adm.TotalTickets > uint64(prof.Wire.Tickets) {
		return adm, spec.NewDiag(spec.ErrBudget, req.Span, "actor mesh exceeds v1 caps")
	}
	return adm, nil
}

func (f *fakeSessions) CheckProtocol(proto spec.ProtocolDefIR, codecs spec.CodecRegistry, prof spec.Profile) []*spec.Diag {
	return nil
}

func (f *fakeSessions) CheckTallyQuorum(roundA, roundB spec.ScopeID, hasRoundB bool, quorum *uint64, span spec.Span) *spec.Diag {
	if quorum != nil && *quorum == 0 {
		return spec.NewDiag(spec.ErrBound, span, "quorum must be positive (>= 1)")
	}
	if hasRoundB && roundA != roundB {
		return spec.NewDiag(spec.ErrScope, span, "tally rounds differ: %s vs %s", roundA, roundB)
	}
	return nil
}

type fakeCodecs struct{}

func (f *fakeCodecs) DerivePacked1(t spec.Type, carrier string, span spec.Span) (spec.CodecDescriptor, *spec.Diag) {
	in := unwrapNoLabel(t)
	if rec, ok := in.(*spec.TRecord); ok && (rec.Tail != "" || rec.TailID > 0) {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for open row %s", t)
	}
	if _, ok := in.(*spec.TFn); ok {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for function type")
	}
	if isCapabilityOrCredential(in) {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for capability/resource %s", t)
	}
	h, _ := spec.DomainHash(spec.DomainCodec, spec.CList(spec.CText("Packed1"), spec.CText(carrier), spec.CText(t.String())))
	return spec.CodecDescriptor{
		Family:    "Packed1",
		Version:   "1",
		TypeName:  t.String(),
		Carrier:   carrier,
		Canonical: true,
		MinUnits:  1,
		MaxUnits:  16,
		Digest:    h,
	}, nil
}

func (f *fakeCodecs) CheckWireFit(t spec.Type, family string, isStream bool, prof spec.Profile, span spec.Span) *spec.Diag {
	in := unwrapNoLabel(t)
	if b, ok := in.(*spec.TBytes); ok {
		maxBytes := maxConstUint64(b.High)
		symbols := maxBytes * 2 // two nibbles per byte
		limit := uint64(prof.Wire.FrameSymbols)
		if isStream {
			limit = uint64(prof.Wire.StreamSymbols)
		}
		if symbols > limit {
			return spec.NewDiag(spec.ErrSize, span, "encoded %s requires up to %d symbols, exceeding limit %d", t, symbols, limit)
		}
	}
	return nil
}

func (f *fakeCodecs) ComputeInterfaceDigest(mod *spec.ModuleIR) (string, error) {
	return fallbackInterfaceDigest(mod, mod.Interface.Exports), nil
}

func (f *fakeCodecs) ComputeTypeDigests(mod *spec.ModuleIR) (map[string]string, error) {
	return fallbackTypeDigests(mod), nil
}

func (f *fakeCodecs) SourcePCMBytes(source []byte) (uint64, uint64, uint64, uint64, uint64) {
	b := uint64(len(source))
	cells := 42 + b
	return b, 0, cells, 512 * cells, 4 * cells
}

func (f *fakeCodecs) PayloadPCMBytes(tokens uint64) (uint64, uint64, uint64, bool) {
	if tokens > 65536 {
		return 0, 0, 0, false
	}
	cells := 2 * tokens
	return cells, 512 * cells, 4 * cells, true
}

type fakeCost struct{}

func (f *fakeCost) Seq(a, b spec.CostSummary) spec.CostSummary {
	out := a.Clone()
	if len(b.Cumulative) > 0 {
		if out.Cumulative == nil {
			out.Cumulative = make(map[string]*big.Int, len(b.Cumulative))
		}
		for k, v := range b.Cumulative {
			if out.Cumulative[k] == nil {
				out.Cumulative[k] = new(big.Int).Set(v)
			} else {
				out.Cumulative[k] = new(big.Int).Add(out.Cumulative[k], v)
			}
		}
	}
	if len(b.DeltaLow) > 0 {
		if out.DeltaLow == nil {
			out.DeltaLow = make(map[string]*big.Int, len(b.DeltaLow))
		}
		for k, v := range b.DeltaLow {
			if out.DeltaLow[k] == nil {
				out.DeltaLow[k] = new(big.Int).Set(v)
			} else {
				out.DeltaLow[k] = new(big.Int).Add(out.DeltaLow[k], v)
			}
		}
	}
	if len(b.DeltaHigh) > 0 {
		if out.DeltaHigh == nil {
			out.DeltaHigh = make(map[string]*big.Int, len(b.DeltaHigh))
		}
		for k, v := range b.DeltaHigh {
			if out.DeltaHigh[k] == nil {
				out.DeltaHigh[k] = new(big.Int).Set(v)
			} else {
				out.DeltaHigh[k] = new(big.Int).Add(out.DeltaHigh[k], v)
			}
		}
	}
	if len(b.Peak) > 0 {
		if out.Peak == nil {
			out.Peak = make(map[string]*big.Int, len(b.Peak))
		}
		for k, pb := range b.Peak {
			da := a.DeltaHigh[k]
			if da == nil {
				da = big.NewInt(0)
			}
			cand := new(big.Int).Add(da, pb)
			if out.Peak[k] == nil || cand.Cmp(out.Peak[k]) > 0 {
				out.Peak[k] = cand
			}
		}
	}
	out.Depth = a.Depth + b.Depth
	return out
}

func (f *fakeCost) Branch(a, b spec.CostSummary) spec.CostSummary {
	out := a.Clone()
	if len(b.Cumulative) > 0 {
		if out.Cumulative == nil {
			out.Cumulative = make(map[string]*big.Int, len(b.Cumulative))
		}
		for k, v := range b.Cumulative {
			if out.Cumulative[k] == nil || v.Cmp(out.Cumulative[k]) > 0 {
				out.Cumulative[k] = new(big.Int).Set(v)
			}
		}
	}
	if len(b.Peak) > 0 {
		if out.Peak == nil {
			out.Peak = make(map[string]*big.Int, len(b.Peak))
		}
		for k, v := range b.Peak {
			if out.Peak[k] == nil || v.Cmp(out.Peak[k]) > 0 {
				out.Peak[k] = new(big.Int).Set(v)
			}
		}
	}
	if b.Depth > out.Depth {
		out.Depth = b.Depth
	}
	return out
}

func (f *fakeCost) Parallel(a, b spec.CostSummary, d uint64) spec.CostSummary { return f.Seq(a, b) }
func (f *fakeCost) Loop(body spec.CostSummary, count uint64) spec.CostSummary {
	if count == 0 || body.IsZero() {
		return spec.CostSummary{}
	}
	var out spec.CostSummary
	cnt := new(big.Int).SetUint64(count)
	if len(body.Cumulative) > 0 {
		out.Cumulative = make(map[string]*big.Int, len(body.Cumulative))
		for k, v := range body.Cumulative {
			out.Cumulative[k] = new(big.Int).Mul(v, cnt)
		}
	}
	if len(body.Peak) > 0 {
		out.Peak = make(map[string]*big.Int, len(body.Peak))
		for k, p := range body.Peak {
			out.Peak[k] = new(big.Int).Set(p)
		}
	}
	out.Depth = body.Depth * count
	return out
}

func (f *fakeCost) CheckAdmission(cs spec.CostSummary, prof spec.Profile, span spec.Span) *spec.Diag {
	if prof.MaxPeakAllocBytes > 0 {
		if p := cs.Peak["alloc_bytes"]; p != nil && p.Cmp(new(big.Int).SetUint64(prof.MaxPeakAllocBytes)) > 0 {
			return spec.NewDiag(spec.ErrBudget, span, "peak alloc %s exceeds cap %d", p, prof.MaxPeakAllocBytes)
		}
	}
	if prof.MaxTotalAllocBytes > 0 {
		if c := cs.Cumulative["alloc_bytes"]; c != nil && c.Cmp(new(big.Int).SetUint64(prof.MaxTotalAllocBytes)) > 0 {
			return spec.NewDiag(spec.ErrBudget, span, "total alloc %s exceeds cap %d", c, prof.MaxTotalAllocBytes)
		}
	}
	return nil
}

func (f *fakeCost) CheckCausalGraph(nodes []spec.ActivationNode, edges []spec.ActivationEdge, span spec.Span) *spec.Diag {
	return nil
}

func (f *fakeCost) CheckMounted(windows, rowsPerWindow uint64, prof spec.Profile, span spec.Span) (uint64, *spec.Diag) {
	total := windows * rowsPerWindow
	if total > prof.MaxMountedOccurrences {
		return total, spec.NewDiag(spec.ErrBudget, span, "mounted occurrences %d exceed cap %d", total, prof.MaxMountedOccurrences)
	}
	return total, nil
}

func (f *fakeCost) CheckWindowedSearch(w, o, s, p uint64, span spec.Span) *spec.Diag { return nil }

// --- AST construction helpers ---

func sp(line int) spec.Span {
	return spec.Span{File: "test.fari", Start: spec.Pos{Offset: line * 10, Line: line, Col: 1}, End: spec.Pos{Offset: line*10 + 5, Line: line, Col: 6}}
}

func namedT(name string, args ...spec.StaticArgAST) *spec.NamedTypeExpr {
	return &spec.NamedTypeExpr{Name: name, Args: args, Span: sp(1)}
}

func argT(t spec.TypeExpr) spec.StaticArgAST {
	return spec.StaticArgAST{Type: t, Span: sp(1)}
}

func argN(v string) spec.StaticArgAST {
	return spec.StaticArgAST{Nat: &spec.NatAST{Op: "const", Value: v, Span: sp(1)}, Raw: v, Span: sp(1)}
}

func argNVar(name string) spec.StaticArgAST {
	return spec.StaticArgAST{Nat: &spec.NatAST{Op: "var", Value: name, Span: sp(1)}, Raw: name, Span: sp(1)}
}

func argRaw(r string) spec.StaticArgAST {
	return spec.StaticArgAST{Raw: r, Span: sp(1)}
}

func binder(name, kind string) spec.BinderAST {
	return spec.BinderAST{Name: name, Kind: spec.KindAST{Name: kind, Span: sp(1)}, Span: sp(1)}
}

func ident(name string) *spec.IdentExpr {
	return &spec.IdentExpr{Name: name, Span: sp(1)}
}

func intLit(raw, suffix string) *spec.IntLitExpr {
	return &spec.IntLitExpr{Raw: raw, Suffix: suffix, Span: sp(1)}
}

func call(name string, args ...spec.Expr) *spec.CallExpr {
	return &spec.CallExpr{Callee: ident(name), Args: args, Span: sp(1)}
}

func callT(name string, targs []spec.StaticArgAST, args ...spec.Expr) *spec.CallExpr {
	return &spec.CallExpr{Callee: ident(name), TypeArgs: targs, Args: args, Span: sp(1)}
}

func assertAdmit(t *testing.T, file *spec.File, prof spec.Profile) *spec.ModuleIR {
	t.Helper()
	deps := testDeps()
	mod, diags := Check(file, deps, prof)
	if diags.HasErrors() {
		t.Fatalf("expected admit, got diagnostics:\n%s", diags.Error())
	}
	reDiags := Recheck(mod, deps, prof)
	if reDiags.HasErrors() {
		t.Fatalf("expected Recheck to pass cleanly, got:\n%s", reDiags.Error())
	}
	if !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
		t.Fatalf("expected Rechecked=true and ProofsOK=true, got %+v", mod.Admission)
	}
	return mod
}

func assertReject(t *testing.T, file *spec.File, prof spec.Profile, wantCode spec.DiagCode) spec.DiagList {
	t.Helper()
	_, diags := Check(file, testDeps(), prof)
	if !diags.HasCode(wantCode) {
		t.Fatalf("expected diagnostic %s, got:\n%s", wantCode, diags.Error())
	}
	return diags
}

// --- Tests covering Acceptance Criteria 1–11 ---

func TestKindsAliasesDerivesAndLimits(t *testing.T) {
	prof := spec.DefaultProfile()

	// T01-01, T01-02, T01-03, T01-04: Window, Vec, Text, <32>
	t.Run("T01-01_to_T01-04_basic_types_and_glyph", func(t *testing.T) {
		f := &spec.File{
			Module: "t01",
			Source: spec.NewSourceFile("t01.fari", []byte("fari 4\n")),
			Decls: []spec.Decl{
				&spec.RecordDecl{Name: "Task", Fields: []spec.FieldAST{{Name: "ok", Type: namedT("Bool")}}, Span: sp(1)},
				&spec.TypeDecl{Name: "W", Body: namedT("Window", argT(namedT("Task")), argN("32")), Span: sp(2)},
				&spec.TypeDecl{Name: "V", Body: namedT("Vec", argT(namedT("Task")), argN("32")), Span: sp(3)},
				&spec.TypeDecl{Name: "T", Body: namedT("Text", argN("32")), Span: sp(4)},
				&spec.RefrainDecl{
					Export: true,
					Name:   "glyph_test",
					Ret:    namedT("Word", argN("64"), argN("1"), argN("1")),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.GlyphWordExpr{Glyphs: []uint16{32}, Span: sp(5)}, Span: sp(5)}},
					Span:   sp(5),
				},
			},
		}
		mod := assertAdmit(t, f, prof)
		if mod.Types[2].Body.String() != "Utf8<0,32>" {
			t.Fatalf("expected Text<32> == Utf8<0,32>, got %s", mod.Types[2].Body)
		}
	})

	// T01-05: Window<Task, Bool> -> F4-KIND
	t.Run("T01-05_Window_Task_Bool_F4_KIND", func(t *testing.T) {
		f := &spec.File{
			Module: "t0105",
			Decls: []spec.Decl{
				&spec.RecordDecl{Name: "Task", Fields: []spec.FieldAST{{Name: "ok", Type: namedT("Bool")}}, Span: sp(1)},
				&spec.TypeDecl{Name: "Bad", Body: namedT("Window", argT(namedT("Task")), argT(namedT("Bool"))), Span: sp(2)},
			},
		}
		assertReject(t, f, prof, spec.ErrKind)
	})

	// T01-06: Window<Ticket, 32> -> F4-KIND
	t.Run("T01-06_Window_Ticket_32_F4_KIND", func(t *testing.T) {
		f := &spec.File{
			Module: "t0106",
			Decls: []spec.Decl{
				&spec.TypeDecl{Name: "Bad", Body: namedT("Window", argT(namedT("Ticket")), argN("32")), Span: sp(1)},
			},
		}
		assertReject(t, f, prof, spec.ErrKind)
	})

	// Reject derives on transparent alias, cyclic alias, and nesting > 64 -> F4-LIMIT
	t.Run("transparent_alias_derives_cycle_nesting", func(t *testing.T) {
		fDer := &spec.File{
			Module: "der",
			Decls:  []spec.Decl{&spec.TypeDecl{Name: "Score", Body: namedT("Range", argN("0"), argN("100")), Derives: []string{"Data"}, Span: sp(1)}},
		}
		assertReject(t, fDer, prof, spec.ErrKind)

		fCyc := &spec.File{
			Module: "cyc",
			Decls: []spec.Decl{
				&spec.TypeDecl{Name: "A", Body: namedT("Option", argT(namedT("B"))), Span: sp(1)},
				&spec.TypeDecl{Name: "B", Body: namedT("Option", argT(namedT("A"))), Span: sp(2)},
			},
		}
		assertReject(t, fCyc, prof, spec.ErrRecur)

		// Deep nesting > 64 -> F4-LIMIT
		var deep spec.TypeExpr = namedT("Bool")
		for i := 0; i < 66; i++ {
			deep = namedT("Option", argT(deep))
		}
		fDeep := &spec.File{
			Module: "deep",
			Decls:  []spec.Decl{&spec.TypeDecl{Name: "Deep", Body: deep, Span: sp(1)}},
		}
		assertReject(t, fDeep, prof, spec.ErrLimit)
	})

	// T01-09: TaskId != ActorId (identical 16-byte opaque layouts) -> F4-TYPE
	t.Run("T01-09_opaque_lineage_distinct_F4_TYPE", func(t *testing.T) {
		f := &spec.File{
			Module: "t0109",
			Decls: []spec.Decl{
				&spec.TypeDecl{Opaque: true, Name: "TaskId", Body: namedT("Bytes", argN("16"), argN("16")), Derives: []string{"Data", "Eq"}, Span: sp(1)},
				&spec.TypeDecl{Opaque: true, Name: "ActorId", Body: namedT("Bytes", argN("16"), argN("16")), Derives: []string{"Data", "Eq"}, Span: sp(2)},
				&spec.RefrainDecl{
					Name: "cmp",
					Args: []spec.FieldAST{{Name: "a", Type: namedT("TaskId")}, {Name: "b", Type: namedT("ActorId")}},
					Ret:  namedT("Bool"),
					Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BinaryExpr{Op: "==", Left: ident("a"), Right: ident("b"), Span: sp(3)}, Span: sp(3)}},
					Span: sp(3),
				},
			},
		}
		assertReject(t, f, prof, spec.ErrType)
	})

	// Derives Data on capability/credential rejected -> F4-KIND
	t.Run("derives_Data_on_credential_and_ticket_rejected", func(t *testing.T) {
		f := &spec.File{
			Module: "badcap",
			Decls: []spec.Decl{
				&spec.TypeDecl{Opaque: true, Name: "BadCred", Body: namedT("Credential"), Derives: []string{"Data"}, Span: sp(1)},
			},
		}
		assertReject(t, f, prof, spec.ErrKind)
	})

	// T09-01: 33 static binders -> F4-LIMIT
	t.Run("T09-01_33_static_binders_F4_LIMIT", func(t *testing.T) {
		var bs []spec.BinderAST
		for i := 0; i < 33; i++ {
			bs = append(bs, binder(fmt.Sprintf("T%d", i), "Type"))
		}
		f := &spec.File{
			Module: "t0901",
			Decls: []spec.Decl{
				&spec.RefrainDecl{Name: "too_many", Params: bs, Ret: namedT("Unit"), Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(1)}, Span: sp(1)}}, Span: sp(1)},
			},
		}
		assertReject(t, f, prof, spec.ErrLimit)
	})

	// Type-node cap enforcement -> F4-LIMIT
	t.Run("type_node_cap_F4_LIMIT", func(t *testing.T) {
		smallProf := prof
		smallProf.MaxTypeNodes = 5
		f := &spec.File{
			Module: "nodes",
			Decls: []spec.Decl{
				&spec.TypeDecl{Name: "Big", Body: &spec.TupleTypeExpr{Elems: []spec.TypeExpr{
					namedT("Bool"), namedT("Bool"), namedT("Bool"), namedT("Bool"), namedT("Bool"), namedT("Bool"),
				}, Span: sp(1)}, Span: sp(1)},
			},
		}
		assertReject(t, f, smallProf, spec.ErrLimit)
	})
}

func TestRowsEffectsInferenceAndSubtyping(t *testing.T) {
	prof := spec.DefaultProfile()

	// T01-08: identity_of(fields(task)) -> TaskId
	t.Run("T01-08_identity_of_fields_task", func(t *testing.T) {
		f := &spec.File{
			Module: "t0108",
			Decls: []spec.Decl{
				&spec.TypeDecl{Opaque: true, Name: "TaskId", Body: namedT("Bytes", argN("16"), argN("16")), Derives: []string{"Data", "Eq"}, Span: sp(1)},
				&spec.RecordDecl{Name: "Task", Fields: []spec.FieldAST{
					{Name: "id", Type: namedT("TaskId")},
					{Name: "done", Type: namedT("Bool")},
				}, Span: sp(2)},
				&spec.RefrainDecl{
					Name:   "identity_of",
					Params: []spec.BinderAST{binder("R", "Row")},
					Args:   []spec.FieldAST{{Name: "row", Type: &spec.RecordTypeExpr{Fields: []spec.FieldAST{{Name: "id", Type: namedT("TaskId")}}, Tail: "R", Span: sp(3)}}},
					Ret:    namedT("TaskId"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.FieldAccessExpr{Target: ident("row"), Field: "id", Span: sp(4)}, Span: sp(4)}},
					Span:   sp(3),
				},
				&spec.RefrainDecl{
					Export: true,
					Name:   "get_id",
					Args:   []spec.FieldAST{{Name: "task", Type: namedT("Task")}},
					Ret:    namedT("TaskId"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: call("identity_of", call("fields", ident("task"))), Span: sp(5)}},
					Span:   sp(5),
				},
			},
		}
		assertAdmit(t, f, prof)
	})

	// T01-07: duplicate row label -> F4-ROW
	t.Run("T01-07_duplicate_row_label_F4_ROW", func(t *testing.T) {
		f := &spec.File{
			Module: "t0107",
			Decls: []spec.Decl{
				&spec.TypeDecl{Opaque: true, Name: "TaskId", Body: namedT("Bytes", argN("16"), argN("16")), Derives: []string{"Data"}, Span: sp(1)},
				&spec.RefrainDecl{
					Name:   "identity_of",
					Params: []spec.BinderAST{binder("R", "Row")},
					Args:   []spec.FieldAST{{Name: "row", Type: &spec.RecordTypeExpr{Fields: []spec.FieldAST{{Name: "id", Type: namedT("TaskId")}}, Tail: "R", Span: sp(2)}}},
					Ret:    namedT("TaskId"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.FieldAccessExpr{Target: ident("row"), Field: "id", Span: sp(3)}, Span: sp(3)}},
					Span:   sp(2),
				},
				&spec.RefrainDecl{
					Name: "bad",
					Args: []spec.FieldAST{{Name: "tid", Type: namedT("TaskId")}},
					Ret:  namedT("TaskId"),
					Body: []spec.Stmt{&spec.ReturnStmt{
						Value: callT("identity_of",
							[]spec.StaticArgAST{argT(&spec.RecordTypeExpr{Fields: []spec.FieldAST{{Name: "id", Type: namedT("TaskId")}}, Span: sp(4)})},
							&spec.RecordExpr{Fields: []spec.RecordFieldInit{{Name: "id", Value: ident("tid")}}, Span: sp(4)},
						),
						Span: sp(4),
					}},
					Span: sp(4),
				},
			},
		}
		assertReject(t, f, prof, spec.ErrRow)
	})

	// T02-06: unify R with {id: TaskId, ..R} -> F4-ROW
	t.Run("T02-06_recursive_row_F4_ROW", func(t *testing.T) {
		f := &spec.File{
			Module: "t0206",
			Decls: []spec.Decl{
				&spec.TypeDecl{Opaque: true, Name: "TaskId", Body: namedT("Bytes", argN("16"), argN("16")), Derives: []string{"Data"}, Span: sp(1)},
				&spec.RefrainDecl{
					Name:   "eq_rows",
					Params: []spec.BinderAST{binder("R", "Row")},
					Args: []spec.FieldAST{
						{Name: "a", Type: &spec.RecordTypeExpr{Tail: "R", Span: sp(2)}},
						{Name: "b", Type: &spec.RecordTypeExpr{Fields: []spec.FieldAST{{Name: "id", Type: namedT("TaskId")}}, Tail: "R", Span: sp(2)}},
					},
					Ret: &spec.RecordTypeExpr{Tail: "R", Span: sp(2)},
					Body: []spec.Stmt{
						&spec.ReturnStmt{Value: ident("b"), Span: sp(3)},
					},
					Span: sp(2),
				},
			},
		}
		assertReject(t, f, prof, spec.ErrRow)
	})

	// T02-05: unused static argument without ::<...> -> F4-INFER
	t.Run("T02-05_unused_static_arg_F4_INFER", func(t *testing.T) {
		f := &spec.File{
			Module: "t0205",
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Name:   "phantom",
					Params: []spec.BinderAST{binder("N", "Nat")},
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(1)}, Span: sp(1)}},
					Span:   sp(1),
				},
				&spec.RefrainDecl{
					Name: "caller",
					Ret:  namedT("Bool"),
					Body: []spec.Stmt{&spec.ReturnStmt{Value: call("phantom"), Span: sp(2)}},
					Span: sp(2),
				},
			},
		}
		assertReject(t, f, prof, spec.ErrInfer)
	})

	// T03-08, T03-09, T03-10, T03-11, T03-12: dimensions and intervals
	t.Run("T03-08_to_T03-12_dimensions_and_bounds", func(t *testing.T) {
		// T03-08: 1s == 1000ms -> admit
		f8 := &spec.File{
			Module: "t0308",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "ok", Ret: namedT("Bool"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BinaryExpr{Op: "==", Left: intLit("1", "s"), Right: intLit("1000", "ms"), Span: sp(1)}, Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertAdmit(t, f8, prof)

		// T03-09: 1ms + 1KiB -> F4-UNIT
		f9 := &spec.File{
			Module: "t0309",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "bad", Ret: namedT("UInt"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BinaryExpr{Op: "+", Left: intLit("1", "ms"), Right: intLit("1", "KiB"), Span: sp(1)}, Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertReject(t, f9, prof, spec.ErrUnit)

		// T03-10: 15% percent of 11MiB -> 1730150 bytes
		f10 := &spec.File{
			Module: "t0310",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "pct", Ret: namedT("Quantity", argRaw("bytes"), argN("1730150"), argN("1730150")),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BinaryExpr{Op: "percent_of", Left: intLit("15", "%"), Right: intLit("11", "MiB"), Span: sp(1)}, Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertAdmit(t, f10, prof)

		// T03-11: 180% as Share -> F4-BOUND
		f11 := &spec.File{
			Module: "t0311",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "bad_share", Ret: namedT("Share"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: intLit("180", "%"), Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertReject(t, f11, prof, spec.ErrBound)

		// T03-12: MaxUint64 + 1 -> F4-BOUND
		f12 := &spec.File{
			Module: "t0312",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "ovf", Ret: namedT("UInt"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BinaryExpr{Op: "+", Left: intLit(fmt.Sprintf("%d", uint64(math.MaxUint64)), ""), Right: intLit("1", ""), Span: sp(1)}, Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertReject(t, f12, prof, spec.ErrBound)
	})
}

func TestGADTsExistentialsAndCoverage(t *testing.T) {
	prof := spec.DefaultProfile()

	// T01-10 & T01-11: GADT Request<T> arm refinement admitted and mismatch rejected
	t.Run("T01-10_admit_and_T01-11_reject_GADT", func(t *testing.T) {
		commonDecls := []spec.Decl{
			&spec.TypeDecl{Opaque: true, Name: "TaskId", Body: namedT("Bytes", argN("16"), argN("16")), Derives: []string{"Data", "Eq"}, Span: sp(1)},
			&spec.ChoiceDecl{Name: "Status", Variants: []spec.VariantAST{
				{Name: "Ready", Span: sp(2)},
				{Name: "Done", Span: sp(2)},
			}, Span: sp(2)},
			&spec.RecordDecl{Name: "Task", Fields: []spec.FieldAST{
				{Name: "id", Type: namedT("TaskId")},
				{Name: "status", Type: namedT("Status")},
			}, Span: sp(3)},
			&spec.ChoiceDecl{
				Name:   "Request",
				Params: []spec.BinderAST{binder("T", "Data")},
				Variants: []spec.VariantAST{
					{Name: "StatusOf", Payload: []spec.PayloadAST{{Type: namedT("TaskId")}}, Returns: namedT("Request", argT(namedT("Status"))), Span: sp(4)},
					{Name: "IsReady", Payload: []spec.PayloadAST{{Type: namedT("TaskId")}}, Returns: namedT("Request", argT(namedT("Bool"))), Span: sp(5)},
				},
				Span: sp(4),
			},
		}

		// T01-10: admit
		fOK := &spec.File{
			Module: "t0110",
			Decls: append(append([]spec.Decl(nil), commonDecls...), &spec.RefrainDecl{
				Name:   "answer",
				Params: []spec.BinderAST{binder("T", "Data")},
				Args:   []spec.FieldAST{{Name: "r", Type: namedT("Request", argT(namedT("T")))}, {Name: "task", Type: namedT("Task")}},
				Ret:    namedT("Option", argT(namedT("T"))),
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.MatchExpr{
						Scrutinees: []spec.Expr{ident("r")},
						Arms: []spec.MatchArm{
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "StatusOf", Args: []spec.Pattern{&spec.VarPat{Name: "id"}}}},
								Body: call("Some", &spec.FieldAccessExpr{Target: ident("task"), Field: "status", Span: sp(6)}), Span: sp(6)},
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "IsReady", Args: []spec.Pattern{&spec.VarPat{Name: "id"}}}},
								Body: call("Some", call("is_ready", &spec.FieldAccessExpr{Target: ident("task"), Field: "status", Span: sp(7)})), Span: sp(7)},
						},
						Span: sp(6),
					},
					Span: sp(6),
				}},
				Span: sp(6),
			}),
		}
		assertAdmit(t, fOK, prof)

		// T01-11: returning Status in IsReady arm where T = Bool -> F4-TYPE
		fBad := &spec.File{
			Module: "t0111",
			Decls: append(append([]spec.Decl(nil), commonDecls...), &spec.RefrainDecl{
				Name:   "bad_answer",
				Params: []spec.BinderAST{binder("T", "Data")},
				Args:   []spec.FieldAST{{Name: "r", Type: namedT("Request", argT(namedT("T")))}, {Name: "task", Type: namedT("Task")}},
				Ret:    namedT("Option", argT(namedT("T"))),
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.MatchExpr{
						Scrutinees: []spec.Expr{ident("r")},
						Arms: []spec.MatchArm{
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "StatusOf", Args: []spec.Pattern{&spec.VarPat{Name: "id"}}}},
								Body: call("Some", &spec.FieldAccessExpr{Target: ident("task"), Field: "status", Span: sp(6)}), Span: sp(6)},
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "IsReady", Args: []spec.Pattern{&spec.VarPat{Name: "id"}}}},
								Body: call("Some", &spec.FieldAccessExpr{Target: ident("task"), Field: "status", Span: sp(7)}), Span: sp(7)},
						},
						Span: sp(6),
					},
					Span: sp(6),
				}},
				Span: sp(6),
			}),
		}
		assertReject(t, fBad, prof, spec.ErrType)
	})

	// T02-07: hidden length witness escapes open -> F4-ESCAPE
	t.Run("T02-07_existential_escape_F4_ESCAPE", func(t *testing.T) {
		f := &spec.File{
			Module: "t0207",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "escape_len",
				Args: []spec.FieldAST{{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))}},
				Ret:  namedT("Unit"),
				Body: []spec.Stmt{
					&spec.OpenStmt{
						Target:  call("freeze", ident("xs")),
						Static:  "K",
						Binding: "vx",
						Body:    []spec.Stmt{&spec.ExprStmt{Expr: ident("vx"), Span: sp(2)}},
						Span:    sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, f, prof, spec.ErrEscape)
	})

	// T02-11: existential closure capturing endpoint exported past dialogue -> F4-SCOPE
	t.Run("T02-11_existential_scope_escape_F4_SCOPE", func(t *testing.T) {
		exTy := &spec.ExistsTypeExpr{
			Binder: binder("S", "Scope"),
			Body: &spec.FnTypeExpr{
				Once:    true,
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "send", Index: "S"}}, Span: sp(1)},
				Span:    sp(1),
			},
			Span: sp(1),
		}
		f := &spec.File{
			Module: "t0211",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "smuggle",
				Ret:  exTy,
				Body: []spec.Stmt{
					&spec.ScopeStmt{
						ScopeVar: "C",
						Body: []spec.Stmt{
							&spec.ReturnStmt{
								Value: &spec.PackExpr{
									Witness: argRaw("C"),
									Value: &spec.ClosureExpr{
										Once: true,
										Body: &spec.UnitLitExpr{Span: sp(3)},
										Span: sp(3),
									},
									Span: sp(3),
								},
								Span: sp(3),
							},
						},
						Span: sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, f, prof, spec.ErrScope)
	})

	// T02-08, T02-09, T02-10: coverage and shadowing
	t.Run("T02-08_to_T02-10_coverage_and_shadowing", func(t *testing.T) {
		stDecl := &spec.ChoiceDecl{Name: "Status", Variants: []spec.VariantAST{{Name: "Ready"}, {Name: "Done"}}, Span: sp(1)}
		// T02-08: guarded Ready + Done only -> F4-COVER
		f8 := &spec.File{Module: "t0208", Decls: []spec.Decl{stDecl, &spec.RefrainDecl{
			Name: "g", Args: []spec.FieldAST{{Name: "s", Type: namedT("Status")}, {Name: "b", Type: namedT("Bool")}}, Ret: namedT("Bool"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.MatchExpr{
				Scrutinees: []spec.Expr{ident("s")},
				Arms: []spec.MatchArm{
					{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Ready"}}, Guard: ident("b"), Body: &spec.BoolLitExpr{Value: true}, Span: sp(2)},
					{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Done"}}, Body: &spec.BoolLitExpr{Value: false}, Span: sp(3)},
				},
				Span: sp(2),
			}, Span: sp(2)}}, Span: sp(2),
		}}}
		assertReject(t, f8, prof, spec.ErrCover)

		// T02-09: Ready twice -> F4-SHADOW
		f9 := &spec.File{Module: "t0209", Decls: []spec.Decl{stDecl, &spec.RefrainDecl{
			Name: "dup", Args: []spec.FieldAST{{Name: "s", Type: namedT("Status")}}, Ret: namedT("Bool"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.MatchExpr{
				Scrutinees: []spec.Expr{ident("s")},
				Arms: []spec.MatchArm{
					{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Ready"}}, Body: &spec.BoolLitExpr{Value: true}, Span: sp(2)},
					{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Ready"}}, Body: &spec.BoolLitExpr{Value: false}, Span: sp(3)},
					{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Done"}}, Body: &spec.BoolLitExpr{Value: false}, Span: sp(4)},
				},
				Span: sp(2),
			}, Span: sp(2)}}, Span: sp(2),
		}}}
		assertReject(t, f9, prof, spec.ErrShadow)

		// T02-10: guarded Ready followed by wildcard -> admit
		f10 := &spec.File{Module: "t0210", Decls: []spec.Decl{stDecl, &spec.RefrainDecl{
			Name: "ok", Args: []spec.FieldAST{{Name: "s", Type: namedT("Status")}, {Name: "b", Type: namedT("Bool")}}, Ret: namedT("Bool"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.MatchExpr{
				Scrutinees: []spec.Expr{ident("s")},
				Arms: []spec.MatchArm{
					{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Ready"}}, Guard: ident("b"), Body: &spec.BoolLitExpr{Value: true}, Span: sp(2)},
					{Patterns: []spec.Pattern{&spec.WildPat{Span: sp(3)}}, Body: &spec.BoolLitExpr{Value: false}, Span: sp(3)},
				},
				Span: sp(2),
			}, Span: sp(2)}}, Span: sp(2),
		}}}
		assertAdmit(t, f10, prof)
	})
}

func TestFlowRefinementsAndRecursion(t *testing.T) {
	prof := spec.DefaultProfile()

	// T03-01: Vec<T,N> append self -> Vec<T,2*N>
	t.Run("T03-01_mirror_Vec_2N", func(t *testing.T) {
		twoN := &spec.NatAST{Op: "*", Left: &spec.NatAST{Op: "const", Value: "2"}, Right: &spec.NatAST{Op: "var", Value: "N"}, Span: sp(1)}
		f := &spec.File{
			Module: "t0301",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Export: true,
				Name:   "mirror",
				Params: []spec.BinderAST{binder("T", "Data"), binder("N", "Nat")},
				Args:   []spec.FieldAST{{Name: "xs", Type: namedT("Vec", argT(namedT("T")), argNVar("N"))}},
				Ret:    namedT("Vec", argT(namedT("T")), spec.StaticArgAST{Nat: twoN, Span: sp(1)}),
				Body:   []spec.Stmt{&spec.ReturnStmt{Value: call("append", ident("xs"), ident("xs")), Span: sp(2)}},
				Span:   sp(1),
			}},
		}
		assertAdmit(t, f, prof)
	})

	// T03-02: first_of on Window<T,32> -> F4-BOUND
	t.Run("T03-02_first_of_window_F4_BOUND", func(t *testing.T) {
		f := &spec.File{
			Module: "t0302",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "bad_first",
				Args: []spec.FieldAST{{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: call("first_of", ident("xs")), Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertReject(t, f, prof, spec.ErrBound)
	})

	// T03-03 (admit) & T03-04 (reject F4-BOUND): len(xs)>=2 -> at(xs,1) vs at(ys,1)
	t.Run("T03-03_admit_and_T03-04_reject_flow_refinement", func(t *testing.T) {
		fOK := &spec.File{
			Module: "t0303",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:   "pair",
				Params: []spec.BinderAST{binder("T", "Data"), binder("N", "Nat")},
				Args:   []spec.FieldAST{{Name: "xs", Type: namedT("Window", argT(namedT("T")), argNVar("N"))}},
				Ret:    namedT("Option", argT(&spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("T"), namedT("T")}, Span: sp(1)})),
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: &spec.BinaryExpr{Op: ">=", Left: call("len", ident("xs")), Right: intLit("2", ""), Span: sp(2)},
						Then: []spec.Stmt{
							&spec.ReturnStmt{Value: call("Some", &spec.TupleExpr{Elems: []spec.Expr{
								call("at", ident("xs"), intLit("0", "")),
								call("at", ident("xs"), intLit("1", "")),
							}, Span: sp(3)}), Span: sp(3)},
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: ident("None"), Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		mod := assertAdmit(t, fOK, prof)
		if len(mod.Proofs) < 2 {
			t.Fatalf("expected embedded ProofCerts for at(xs,0) and at(xs,1), got %d", len(mod.Proofs))
		}

		fBad := &spec.File{
			Module: "t0304",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "wrong_var",
				Args: []spec.FieldAST{
					{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
					{Name: "ys", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
				},
				Ret: namedT("Option", argT(namedT("Bool"))),
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: &spec.BinaryExpr{Op: ">=", Left: call("len", ident("xs")), Right: intLit("2", ""), Span: sp(2)},
						Then: []spec.Stmt{&spec.ReturnStmt{Value: call("Some", call("at", ident("ys"), intLit("1", ""))), Span: sp(3)}},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: ident("None"), Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fBad, prof, spec.ErrBound)
	})

	// T03-05 (zip after checked eq -> admit) & T03-06 (zip unproved windows -> F4-BOUND)
	t.Run("T03-05_and_T03-06_zip_length_evidence", func(t *testing.T) {
		fOK := &spec.File{
			Module: "t0305",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "zip_eq",
				Args: []spec.FieldAST{
					{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
					{Name: "ys", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
				},
				Ret: namedT("Window", argT(&spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("Bool"), namedT("Bool")}}), argN("32")),
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: &spec.BinaryExpr{Op: "==", Left: call("len", ident("xs")), Right: call("len", ident("ys")), Span: sp(2)},
						Then: []spec.Stmt{&spec.ReturnStmt{Value: call("zip", ident("xs"), ident("ys")), Span: sp(3)}},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.ListExpr{Span: sp(4)}, Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fOK, prof)

		fBad := &spec.File{
			Module: "t0306",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "zip_unproved",
				Args: []spec.FieldAST{
					{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
					{Name: "ys", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
				},
				Ret:  namedT("Window", argT(&spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("Bool"), namedT("Bool")}}), argN("32")),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: call("zip", ident("xs"), ident("ys")), Span: sp(2)}},
				Span: sp(1),
			}},
		}
		assertReject(t, fBad, prof, spec.ErrBound)
	})

	// T03-07: Fin<0> from 0 -> F4-BOUND; T03-15: N*M -> F4-BOUND
	t.Run("T03-07_Fin0_and_T03-15_nonlinear_F4_BOUND", func(t *testing.T) {
		f7 := &spec.File{
			Module: "t0307",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "fin0", Ret: namedT("Fin", argN("0")),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: intLit("0", ""), Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertReject(t, f7, prof, spec.ErrBound)

		nm := &spec.NatAST{Op: "*", Left: &spec.NatAST{Op: "var", Value: "N"}, Right: &spec.NatAST{Op: "var", Value: "M"}, Span: sp(1)}
		f15 := &spec.File{
			Module: "t0315",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:   "nonlin",
				Params: []spec.BinderAST{binder("N", "Nat"), binder("M", "Nat")},
				Ret:    namedT("Vec", argT(namedT("Bool")), spec.StaticArgAST{Nat: nm, Span: sp(1)}),
				Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.ListExpr{Span: sp(2)}, Span: sp(2)}},
				Span:   sp(1),
			}},
		}
		assertReject(t, f15, prof, spec.ErrBound)
	})

	// T03-16 (bounded self-recursion), T03-17 (polymorphic recursion F4-RECUR), mutual recursion (F4-RECUR)
	t.Run("T03-16_bounded_recursion_T03-17_poly_and_mutual_F4_RECUR", func(t *testing.T) {
		fOK := &spec.File{
			Module: "t0316",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:  "rec",
				Args:  []spec.FieldAST{{Name: "b", Type: namedT("Bool")}},
				Ret:   namedT("UInt"),
				Depth: &spec.NatAST{Op: "const", Value: "3", Span: sp(1)},
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: ident("b"),
						Then: []spec.Stmt{
							&spec.BindStmt{Pattern: &spec.VarPat{Name: "x"}, Value: call("rec", &spec.BoolLitExpr{Value: false}), Span: sp(2)},
							&spec.BindStmt{Pattern: &spec.VarPat{Name: "y"}, Value: call("rec", &spec.BoolLitExpr{Value: false}), Span: sp(3)},
							&spec.ReturnStmt{Value: intLit("1", ""), Span: sp(4)},
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: intLit("0", ""), Span: sp(5)},
				},
				Span: sp(1),
			}},
		}
		mod := assertAdmit(t, fOK, prof)
		if !mod.Refrains[0].IsRecursive || mod.Refrains[0].Branching != 2 {
			t.Fatalf("expected recursive branching=2, got isRec=%v branching=%d", mod.Refrains[0].IsRecursive, mod.Refrains[0].Branching)
		}

		// T03-17: self-call specialized at N+1 -> F4-RECUR
		nPlus1 := &spec.NatAST{Op: "+", Left: &spec.NatAST{Op: "var", Value: "N"}, Right: &spec.NatAST{Op: "const", Value: "1"}, Span: sp(2)}
		fPoly := &spec.File{
			Module: "t0317",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:   "polyrec",
				Params: []spec.BinderAST{binder("N", "Nat")},
				Ret:    namedT("Unit"),
				Depth:  &spec.NatAST{Op: "const", Value: "2", Span: sp(1)},
				Body: []spec.Stmt{
					&spec.ReturnStmt{Value: callT("polyrec", []spec.StaticArgAST{{Nat: nPlus1, Span: sp(2)}}), Span: sp(2)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fPoly, prof, spec.ErrRecur)

		// Mutual recursion a <-> b -> F4-RECUR
		fMut := &spec.File{
			Module: "mut",
			Decls: []spec.Decl{
				&spec.RefrainDecl{Name: "a", Ret: namedT("Unit"), Depth: &spec.NatAST{Op: "const", Value: "2"}, Body: []spec.Stmt{&spec.ReturnStmt{Value: call("b"), Span: sp(1)}}, Span: sp(1)},
				&spec.RefrainDecl{Name: "b", Ret: namedT("Unit"), Depth: &spec.NatAST{Op: "const", Value: "2"}, Body: []spec.Stmt{&spec.ReturnStmt{Value: call("a"), Span: sp(2)}}, Span: sp(2)},
			},
		}
		assertReject(t, fMut, prof, spec.ErrRecur)
	})
}

func TestUsesClosuresEffectsIFCAndAuth(t *testing.T) {
	prof := spec.DefaultProfile()

	// T02-01..T02-04: twice(UInt), twice(Answer), id(Ticket), discard<T:Type>
	t.Run("T02-01_to_T02-04_linear_and_copy", func(t *testing.T) {
		twiceDecl := &spec.RefrainDecl{
			Name:   "twice",
			Params: []spec.BinderAST{binder("T", "Type")},
			Args:   []spec.FieldAST{{Name: "x", Type: namedT("T")}},
			Ret:    &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("T"), namedT("T")}, Span: sp(1)},
			Where:  []spec.PredicateAST{{Name: "Copy", Args: []spec.StaticArgAST{argT(namedT("T"))}, Span: sp(1)}},
			Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.TupleExpr{Elems: []spec.Expr{ident("x"), ident("x")}, Span: sp(2)}, Span: sp(2)}},
			Span:   sp(1),
		}
		// T02-01: admit UInt
		f1 := &spec.File{Module: "t0201", Decls: []spec.Decl{twiceDecl, &spec.RefrainDecl{
			Name: "ok", Ret: &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("UInt"), namedT("UInt")}},
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("twice", intLit("5", "")), Span: sp(3)}}, Span: sp(3),
		}}}
		assertAdmit(t, f1, prof)

		// T02-02: Answer has no Copy -> F4-USE
		f2 := &spec.File{Module: "t0202", Decls: []spec.Decl{twiceDecl, &spec.RefrainDecl{
			Name: "bad", Args: []spec.FieldAST{{Name: "a", Type: namedT("Answer")}},
			Ret:  &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("Answer"), namedT("Answer")}},
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("twice", ident("a")), Span: sp(3)}}, Span: sp(3),
		}}}
		assertReject(t, f2, prof, spec.ErrUse)

		// T02-03: id<T:Type>(x: T) -> T on linear Ticket -> admit!
		f3 := &spec.File{Module: "t0203", Decls: []spec.Decl{
			&spec.RefrainDecl{
				Name: "id", Params: []spec.BinderAST{binder("T", "Type")},
				Args: []spec.FieldAST{{Name: "x", Type: namedT("T")}}, Ret: namedT("T"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("x"), Span: sp(1)}}, Span: sp(1),
			},
			&spec.RefrainDecl{
				Name: "pass", Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}}, Ret: namedT("Ticket"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: call("id", ident("t")), Span: sp(2)}}, Span: sp(2),
			},
		}}
		assertAdmit(t, f3, prof)

		// T02-04: discard<T:Type>(x: T) -> Unit -> F4-USE (requires Drop(T))
		f4 := &spec.File{Module: "t0204", Decls: []spec.Decl{
			&spec.RefrainDecl{
				Name: "discard", Params: []spec.BinderAST{binder("T", "Type")},
				Args: []spec.FieldAST{{Name: "x", Type: namedT("T")}}, Ret: namedT("Unit"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(1)}, Span: sp(1)}}, Span: sp(1),
			},
		}}
		assertReject(t, f4, prof, spec.ErrUse)
	})

	// T04-01 (Fn capturing Ticket -> F4-USE) & T04-02 (Once capturing Ticket and settling -> admit)
	t.Run("T04-01_and_T04-02_closures", func(t *testing.T) {
		f1 := &spec.File{Module: "t0401", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_fn", Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}}, Ret: namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
			Body: []spec.Stmt{
				&spec.BindStmt{Pattern: &spec.VarPat{Name: "cb"}, Value: &spec.ClosureExpr{
					Once: false,
					Body: call("await", ident("t")),
					Span: sp(2),
				}, Span: sp(2)},
				&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
			}, Span: sp(1),
		}}}
		assertReject(t, f1, prof, spec.ErrUse)

		f2 := &spec.File{Module: "t0402", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "ok_once", Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}}, Ret: namedT("Reply", argT(namedT("Unit"))),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
			Body: []spec.Stmt{
				&spec.BindStmt{Pattern: &spec.VarPat{Name: "cb"}, Value: &spec.ClosureExpr{
					Once: true,
					Body: call("await", ident("t")),
					Span: sp(2),
				}, Span: sp(2)},
				&spec.ReturnStmt{Value: call("cb"), Span: sp(3)},
			}, Span: sp(1),
		}}}
		assertAdmit(t, f2, prof)
	})

	// T04-03 (f(move(ticket), try parse(text)) -> F4-USE) & T04-04 (try discarding linear Err -> F4-USE)
	t.Run("T04-03_and_T04-04_try_linear_leaks", func(t *testing.T) {
		f3 := &spec.File{Module: "t0403", Decls: []spec.Decl{
			&spec.RefrainDecl{
				Name: "consume", Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}, {Name: "n", Type: namedT("UInt")}},
				Ret: namedT("Reply", argT(namedT("Unit"))), Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
				Body: []spec.Stmt{&spec.ReturnStmt{Value: call("await", ident("t")), Span: sp(1)}}, Span: sp(1),
			},
			&spec.RefrainDecl{
				Name: "bad_order", Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}, {Name: "txt", Type: namedT("Text", argN("16"))}},
				Ret:     namedT("Reply", argT(namedT("Unit"))),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}, {Kind: "fail"}}},
				Body: []spec.Stmt{
					&spec.ReturnStmt{Value: call("consume", &spec.UnaryExpr{Op: "move", Expr: ident("t"), Span: sp(2)},
						&spec.UnaryExpr{Op: "try", Expr: call("parse", ident("txt")), Span: sp(2)}), Span: sp(2)},
				},
				Span: sp(2),
			},
		}}
		assertReject(t, f3, prof, spec.ErrUse)

		f4 := &spec.File{Module: "t0404", Decls: []spec.Decl{&spec.RefrainDecl{
			Name:    "bad_try",
			Args:    []spec.FieldAST{{Name: "r", Type: namedT("Result", argT(namedT("Bool")), argT(namedT("Ticket")))}},
			Ret:     namedT("Bool"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "fail"}}},
			Body:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.UnaryExpr{Op: "try", Expr: ident("r"), Span: sp(1)}, Span: sp(1)}},
			Span:    sp(1),
		}}}
		assertReject(t, f4, prof, spec.ErrUse)
	})

	// T04-05..T04-12: effects, auth, IFC, release, retry
	t.Run("T04-05_to_T04-12_effects_auth_flow_retry", func(t *testing.T) {
		// T04-05: play in pure ! {} -> F4-EFFECT
		f5 := &spec.File{Module: "t0405", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "pure_play", Ret: namedT("Unit"),
			Body: []spec.Stmt{&spec.ExprStmt{Expr: call("play_cue", intLit("1", "")), Span: sp(1)}}, Span: sp(1),
		}}}
		assertReject(t, f5, prof, spec.ErrEffect)

		// T04-06: append_writer with CaptureDecision/Grant instead of Writer -> F4-AUTH
		f6 := &spec.File{Module: "t0406", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "no_writer", Args: []spec.FieldAST{{Name: "dec", Type: namedT("CaptureDecision")}}, Ret: namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "record"}}},
			Body:    []spec.Stmt{&spec.ExprStmt{Expr: call("append_writer", ident("dec")), Span: sp(1)}}, Span: sp(1),
		}}}
		assertReject(t, f6, prof, spec.ErrAuth)

		// T04-07: constant public beep on private condition -> F4-FLOW
		f7 := &spec.File{Module: "t0407", Decls: []spec.Decl{&spec.RefrainDecl{
			Name:    "leak_beep",
			Args:    []spec.FieldAST{{Name: "secret", Type: &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: spec.LabelAST{Readers: []string{"alice"}}, Span: sp(1)}}},
			Ret:     namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "play"}}},
			Body: []spec.Stmt{&spec.IfStmt{
				Cond: ident("secret"),
				Then: []spec.Stmt{&spec.ExprStmt{Expr: call("play_cue", intLit("1", "")), Span: sp(2)}},
				Span: sp(2),
			}},
			Span: sp(1),
		}}}
		assertReject(t, f7, prof, spec.ErrFlow)

		// T04-08: select zero-arg public-sink closure using private bit -> F4-FLOW
		f8 := &spec.File{Module: "t0408", Decls: []spec.Decl{&spec.RefrainDecl{
			Name:    "leak_cb",
			Args:    []spec.FieldAST{{Name: "secret", Type: &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: spec.LabelAST{Readers: []string{"alice"}}, Span: sp(1)}}},
			Ret:     namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "play"}}},
			Body: []spec.Stmt{
				&spec.BindStmt{Pattern: &spec.VarPat{Name: "cb"}, Value: &spec.IfExpr{
					Cond: ident("secret"),
					Then: &spec.ClosureExpr{Body: call("play_cue", intLit("1", "")), Span: sp(2)},
					Else: &spec.ClosureExpr{Body: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
					Span: sp(2),
				}, Span: sp(2)},
				&spec.ExprStmt{Expr: call("cb"), Span: sp(4)},
			},
			Span: sp(1),
		}}}
		assertReject(t, f8, prof, spec.ErrFlow)

		// T04-09: public failure message includes private input length -> F4-FLOW
		f9 := &spec.File{Module: "t0409", Decls: []spec.Decl{&spec.RefrainDecl{
			Name:    "leak_len",
			Args:    []spec.FieldAST{{Name: "xs", Type: &spec.LabeledTypeExpr{Inner: namedT("Window", argT(namedT("Bool")), argN("16")), Label: spec.LabelAST{Readers: []string{"alice"}}, Span: sp(1)}}},
			Ret:     namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "fail"}}},
			Body:    []spec.Stmt{&spec.FailStmt{Code: "BadLen", Message: call("len", ident("xs")), Span: sp(2)}},
			Span:    sp(1),
		}}}
		assertReject(t, f9, prof, spec.ErrFlow)

		// T04-10: publish checksum of private recording to everyone -> F4-FLOW
		f10 := &spec.File{Module: "t0410", Decls: []spec.Decl{&spec.RefrainDecl{
			Name:    "leak_sum",
			Args:    []spec.FieldAST{{Name: "rec", Type: &spec.LabeledTypeExpr{Inner: namedT("Bytes", argN("1"), argN("16")), Label: spec.LabelAST{Readers: []string{"alice"}}, Span: sp(1)}}},
			Ret:     namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "publish"}}},
			Body:    []spec.Stmt{&spec.ExprStmt{Expr: call("publish", call("checksum", ident("rec"))), Span: sp(2)}},
			Span:    sp(1),
		}}}
		assertReject(t, f10, prof, spec.ErrFlow)

		// T04-11: public input to smaller audience with permit -> admit (reader set shrinks!)
		f11 := &spec.File{Module: "t0411", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "shrink_ok",
			Args: []spec.FieldAST{
				{Name: "pm", Type: namedT("SendPermit", argRaw("S"), argRaw("team"))},
				{Name: "msg", Type: namedT("Bool")},
			},
			Ret:     namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "publish"}}},
			Body:    []spec.Stmt{&spec.ExprStmt{Expr: call("publish", ident("pm"), ident("msg")), Span: sp(2)}},
			Span:    sp(1),
		}}}
		assertAdmit(t, f11, prof)

		// T04-12: retry uncertain delivery with spent permission -> F4-RETRY
		f12 := &spec.File{Module: "t0412", Decls: []spec.Decl{&spec.RefrainDecl{
			Name:    "bad_retry",
			Args:    []spec.FieldAST{{Name: "pm", Type: namedT("SendPermit", argRaw("S"))}},
			Ret:     namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "send"}, {Kind: "await"}}},
			Body: []spec.Stmt{&spec.EncoreStmt{
				Retries: 2,
				Body: []spec.Stmt{
					&spec.BindStmt{Pattern: &spec.VarPat{Name: "tkt"}, Value: call("submit", intLit("1", ""), ident("pm")), Span: sp(2)},
					&spec.ExprStmt{Expr: call("await", ident("tkt")), Span: sp(3)},
				},
				Span: sp(2),
			}},
			Span: sp(1),
		}}}
		assertReject(t, f12, prof, spec.ErrRetry)

		// T08-11: open_writer missing explicit Start -> F4-AUTH
		f811 := &spec.File{Module: "t0811", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "missing_start",
			Args: []spec.FieldAST{
				{Name: "ow", Type: namedT("Owner", argRaw("S"))},
				{Name: "dec", Type: namedT("CaptureDecision")},
			},
			Ret:     namedT("Unit"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "record"}}},
			Body:    []spec.Stmt{&spec.ExprStmt{Expr: call("open_writer", ident("ow"), ident("dec")), Span: sp(2)}},
			Span:    sp(1),
		}}}
		assertReject(t, f811, prof, spec.ErrAuth)
	})
}

func TestConversationsActorsCodecsPatchesAndPrograms(t *testing.T) {
	prof := spec.DefaultProfile()

	// Base conversation T05-01..T05-18
	t.Run("T05_base_conversation_frames", func(t *testing.T) {
		// Happy path from Chapter 05: part -> end -> which -> clarify -> echo!
		fOK := &spec.File{
			Module: "t05_ok",
			Stmts: []spec.Stmt{
				&spec.FrameStmt{Target: "opening", Sender: "a", Kind: "part", Glyphs: []uint16{0, 16}, Span: sp(1)},
				&spec.FrameStmt{Target: "whole", Sender: "a", Kind: "end", Glyphs: []uint16{63}, Ref: "opening", Span: sp(2)},
				&spec.FrameStmt{Target: "q", Sender: "b", Kind: "which", Ref: "whole", Span: sp(3)},
				&spec.FrameStmt{Target: "explanation", Sender: "a", Kind: "clarify", Payload: &spec.IdentExpr{Name: "whole", Prefix: '$', Span: sp(4)}, Ref: "q", Span: sp(4)},
				&spec.FrameStmt{Target: "heard", Sender: "b", Kind: "echo", Payload: &spec.IdentExpr{Name: "explanation", Prefix: '$', Span: sp(5)}, Ref: "explanation", Span: sp(5)},
				&spec.ExpectStmt{Cond: &spec.BinaryExpr{Op: "==", Left: ident("heard"), Right: ident("whole"), Span: sp(6)}, Span: sp(6)},
			},
		}
		assertAdmit(t, fOK, prof)

		// T05-02: say length 0 -> F4-SIZE
		assertReject(t, &spec.File{Module: "t0502", Stmts: []spec.Stmt{
			&spec.FrameStmt{Sender: "a", Kind: "say", Span: sp(1)},
		}}, prof, spec.ErrSize)

		// T05-03: echo without reference -> F4-PROTOCOL
		assertReject(t, &spec.File{Module: "t0503", Stmts: []spec.Stmt{
			&spec.FrameStmt{Sender: "a", Kind: "echo", Glyphs: []uint16{1}, Span: sp(1)},
		}}, prof, spec.ErrProtocol)

		// T05-06: which citing own say -> F4-PROTOCOL
		assertReject(t, &spec.File{Module: "t0506", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "s", Sender: "a", Kind: "say", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Target: "q", Sender: "a", Kind: "which", Ref: "s", Span: sp(2)},
		}}, prof, spec.ErrProtocol)

		// T05-07: which citing peer which -> F4-PROTOCOL
		assertReject(t, &spec.File{Module: "t0507", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "s", Sender: "a", Kind: "say", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Target: "q", Sender: "b", Kind: "which", Ref: "s", Span: sp(2)},
			&spec.FrameStmt{Target: "q2", Sender: "a", Kind: "which", Ref: "q", Span: sp(3)},
		}}, prof, spec.ErrProtocol)

		// T05-08: unanswered question is legal (affine drops)
		assertAdmit(t, &spec.File{Module: "t0508", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "s", Sender: "a", Kind: "say", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Target: "q", Sender: "b", Kind: "which", Ref: "s", Span: sp(2)},
		}}, prof)

		// T05-09: clarify twice through alias of question -> F4-USE
		assertReject(t, &spec.File{Module: "t0509", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "s", Sender: "a", Kind: "say", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Target: "q", Sender: "b", Kind: "which", Ref: "s", Span: sp(2)},
			&spec.BindStmt{Pattern: &spec.VarPat{Name: "q2"}, Value: ident("q"), Span: sp(3)},
			&spec.FrameStmt{Sender: "a", Kind: "clarify", Glyphs: []uint16{2}, Ref: "q", Span: sp(4)},
			&spec.FrameStmt{Sender: "a", Kind: "clarify", Glyphs: []uint16{3}, Ref: "q2", Span: sp(5)},
		}}, prof, spec.ErrUse)

		// T05-10: clarify after one preceding arm might have clarified -> F4-USE
		assertReject(t, &spec.File{Module: "t0510", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "s", Sender: "a", Kind: "say", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Target: "q", Sender: "b", Kind: "which", Ref: "s", Span: sp(2)},
			&spec.IfStmt{
				Cond: &spec.BoolLitExpr{Value: true, Span: sp(3)},
				Then: []spec.Stmt{&spec.FrameStmt{Sender: "a", Kind: "clarify", Glyphs: []uint16{2}, Ref: "q", Span: sp(4)}},
				Span: sp(3),
			},
			&spec.FrameStmt{Sender: "a", Kind: "clarify", Glyphs: []uint16{3}, Ref: "q", Span: sp(5)},
		}}, prof, spec.ErrUse)

		// T05-12: copy provisional part as payload -> F4-PROTOCOL
		assertReject(t, &spec.File{Module: "t0512", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "p", Sender: "a", Kind: "part", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Sender: "b", Kind: "say", Payload: &spec.IdentExpr{Name: "p", Prefix: '$', Span: sp(2)}, Span: sp(2)},
			&spec.FrameStmt{Sender: "a", Kind: "end", Ref: "p", Span: sp(3)},
		}}, prof, spec.ErrProtocol)

		// T05-13: stale tail -> F4-USE
		assertReject(t, &spec.File{Module: "t0513", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "p1", Sender: "a", Kind: "part", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Target: "p2", Sender: "a", Kind: "part", Glyphs: []uint16{2}, Ref: "p1", Span: sp(2)},
			&spec.FrameStmt{Sender: "a", Kind: "end", Ref: "p1", Span: sp(3)},
		}}, prof, spec.ErrUse)

		// T05-14: cancel with one glyph -> F4-PROTOCOL
		assertReject(t, &spec.File{Module: "t0514", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "p1", Sender: "a", Kind: "part", Glyphs: []uint16{1}, Span: sp(1)},
			&spec.FrameStmt{Sender: "a", Kind: "cancel", Glyphs: []uint16{2}, Ref: "p1", Span: sp(2)},
		}}, prof, spec.ErrProtocol)

		// T05-15 (65536 admit) & T05-16 (65537 -> F4-SIZE) & T05-17 (4097 single frame -> F4-SIZE)
		chunk := make([]uint16, 4096)
		stmts15 := make([]spec.Stmt, 0, 17)
		for i := 0; i < 16; i++ {
			ref := ""
			if i > 0 {
				ref = fmt.Sprintf("p%d", i-1)
			}
			stmts15 = append(stmts15, &spec.FrameStmt{Target: fmt.Sprintf("p%d", i), Sender: "a", Kind: "part", Glyphs: chunk, Ref: ref, Span: sp(i + 1)})
		}
		stmts16 := append(append([]spec.Stmt(nil), stmts15...), &spec.FrameStmt{Target: "done", Sender: "a", Kind: "end", Glyphs: []uint16{1}, Ref: "p15", Span: sp(17)})
		stmts15 = append(stmts15, &spec.FrameStmt{Target: "done", Sender: "a", Kind: "end", Ref: "p15", Span: sp(17)})
		assertAdmit(t, &spec.File{Module: "t0515", Stmts: stmts15}, prof)
		assertReject(t, &spec.File{Module: "t0516", Stmts: stmts16}, prof, spec.ErrSize)

		// T05-17: assembled 4097-symbol value copied into single say frame -> F4-SIZE
		assertReject(t, &spec.File{Module: "t0517", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "p0", Sender: "a", Kind: "part", Glyphs: chunk, Span: sp(1)},
			&spec.FrameStmt{Target: "big", Sender: "a", Kind: "end", Glyphs: []uint16{1}, Ref: "p0", Span: sp(2)},
			&spec.FrameStmt{Sender: "b", Kind: "say", Payload: &spec.IdentExpr{Name: "big", Prefix: '$', Span: sp(3)}, Span: sp(3)},
		}}, prof, spec.ErrSize)

		// T05-18: unclosed live tail at finish -> F4-USE
		assertReject(t, &spec.File{Module: "t0518", Stmts: []spec.Stmt{
			&spec.FrameStmt{Target: "p0", Sender: "a", Kind: "part", Glyphs: []uint16{1}, Span: sp(1)},
		}}, prof, spec.ErrUse)
	})

	// T05-19..T05-29: actors, roles, mesh, tally
	t.Run("T05_actors_roles_and_tally", func(t *testing.T) {
		// T05-20: previous in threaded role -> F4-ROLE
		assertReject(t, &spec.File{Module: "t0520", Decls: []spec.Decl{
			&spec.ActorDecl{Role: "worker", Mode: "threaded", Threads: 2, Handlers: []spec.HandlerAST{
				{Act: "say", Body: []spec.Stmt{&spec.ExprStmt{Expr: &spec.PreviousExpr{Span: sp(2)}, Span: sp(2)}}, Span: sp(2)},
			}, Span: sp(1)},
		}}, prof, spec.ErrRole)

		// T05-21: send inside actor handler -> F4-ROLE
		assertReject(t, &spec.File{Module: "t0521", Decls: []spec.Decl{
			&spec.ActorDecl{Role: "worker", Mode: "serial", Handlers: []spec.HandlerAST{
				{Act: "say", Body: []spec.Stmt{&spec.FrameStmt{Sender: "worker", Kind: "say", Glyphs: []uint16{1}, Span: sp(2)}}, Span: sp(2)},
			}, Span: sp(1)},
		}}, prof, spec.ErrRole)

		// T05-22: 8 serial recipients in 2-worker pool + 1 unpooled caller -> admit (9 actors, 3 workers)
		mod22 := assertAdmit(t, &spec.File{Module: "t0522", Decls: []spec.Decl{
			&spec.PoolDecl{Name: "workers", Threads: 2, Span: sp(1)},
			&spec.ActorDecl{Role: "recv", Mode: "serial", Pool: "workers", Count: 8, Span: sp(2)},
			&spec.ActorDecl{Role: "caller", Mode: "serial", Count: 1, Threads: 1, Span: sp(3)},
		}}, prof)
		if mod22.Explain.CostContributors["mesh_actors"] != "9" || mod22.Explain.CostContributors["mesh_workers"] != "3" {
			t.Fatalf("unexpected mesh totals: %+v", mod22.Explain.CostContributors)
		}

		// T05-28: majority quorum 0 -> F4-BOUND; T05-29: tally round mismatch -> F4-SCOPE
		assertReject(t, &spec.File{Module: "t0528", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_q", Args: []spec.FieldAST{{Name: "tl", Type: namedT("Tally", argRaw("R1"), argN("5"))}}, Ret: namedT("Bool"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("majority", ident("tl"), intLit("1", ""), intLit("0", "")), Span: sp(1)}}, Span: sp(1),
		}}}, prof, spec.ErrBound)

		assertReject(t, &spec.File{Module: "t0529", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_rnd",
			Args: []spec.FieldAST{
				{Name: "t1", Type: namedT("Tally", argRaw("R1"), argN("5"))},
				{Name: "t2", Type: namedT("Tally", argRaw("R2"), argN("5"))},
			},
			Ret:  namedT("UInt"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("count", ident("t1"), ident("t2")), Span: sp(1)}}, Span: sp(1),
		}}}, prof, spec.ErrScope)
	})

	// T06-02, T06-11, T06-12, T06-13, T06-15, T07-01, T07-02, T07-10, T08-01..08
	t.Run("T06_T07_T08_codecs_audio_patches_guides_and_hedges", func(t *testing.T) {
		// T06-02: eq(65, "A") -> F4-TYPE
		assertReject(t, &spec.File{Module: "t0602", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_eq", Ret: namedT("Bool"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("eq", intLit("65", ""), &spec.StringLitExpr{Value: "A", Span: sp(1)}), Span: sp(1)}}, Span: sp(1),
		}}}, prof, spec.ErrType)

		// T06-11: derive_packed1 on open row -> F4-CODEC
		assertReject(t, &spec.File{Module: "t0611", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "open_codec", Params: []spec.BinderAST{binder("R", "Row")}, Ret: namedT("Unit"),
			Body: []spec.Stmt{&spec.ExprStmt{
				Expr: callT("derive_packed1", []spec.StaticArgAST{argT(&spec.RecordTypeExpr{Fields: []spec.FieldAST{{Name: "a", Type: namedT("Bool")}}, Tail: "R", Span: sp(1)})}),
				Span: sp(1),
			}}, Span: sp(1),
		}}}, prof, spec.ErrCodec)

		// T06-12: Ascii<1,65536> encoded into one stream -> F4-SIZE (131072 > 65536)
		assertReject(t, &spec.File{Module: "t0612", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "too_wide", Args: []spec.FieldAST{{Name: "s", Type: namedT("Ascii", argN("1"), argN("65536"))}}, Ret: namedT("Unit"),
			Body: []spec.Stmt{&spec.ExprStmt{Expr: call("encode", ident("s"), &spec.StringLitExpr{Value: "stream", Span: sp(1)}), Span: sp(1)}}, Span: sp(1),
		}}}, prof, spec.ErrSize)

		// T06-13: payload_pcm(65536) -> 67108864 PCM bytes
		mod13 := assertAdmit(t, &spec.File{Module: "t0613", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "pcm", Ret: namedT("PCM", argN("32000"), argN("2"), argN("16777216")),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("payload_pcm", intLit("65536", "")), Span: sp(1)}}, Span: sp(1),
		}}}, prof)
		if mod13.Explain.CostContributors["payload_pcm_bytes"] != "67108864" {
			t.Fatalf("expected 67108864 PCM bytes, got %+v", mod13.Explain.CostContributors)
		}

		// T06-15: pass DecodedEvent as live Ref receipt -> F4-AUTH
		assertReject(t, &spec.File{Module: "t0615", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_rcpt", Args: []spec.FieldAST{{Name: "ev", Type: namedT("DecodedEvent", argRaw("say"))}}, Ret: namedT("Ref"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("ev"), Span: sp(1)}}, Span: sp(1),
		}}}, prof, spec.ErrAuth)

		// T07-01: alloc 48, free 32, alloc 40, free 56 -> C=88, P=56, delta=0
		mod71 := assertAdmit(t, &spec.File{Module: "t0701", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "mem", Ret: namedT("Unit"),
			Body: []spec.Stmt{
				&spec.ExprStmt{Expr: call("alloc", intLit("48", "")), Span: sp(1)},
				&spec.ExprStmt{Expr: call("free", intLit("32", "")), Span: sp(2)},
				&spec.ExprStmt{Expr: call("alloc", intLit("40", "")), Span: sp(3)},
				&spec.ExprStmt{Expr: call("free", intLit("56", "")), Span: sp(4)},
			}, Span: sp(1),
		}}}, prof)
		cs := mod71.Refrains[0].Cost
		if cs.Cumulative["alloc_bytes"].Int64() != 88 || cs.Peak["alloc_bytes"].Int64() != 56 || cs.DeltaHigh["alloc_bytes"].Int64() != 0 {
			t.Fatalf("T07-01 unexpected cost summary: C=%v P=%v D=%v", cs.Cumulative["alloc_bytes"], cs.Peak["alloc_bytes"], cs.DeltaHigh["alloc_bytes"])
		}

		// T07-02: mount(32, 32) under compact cap 80 -> F4-BUDGET
		assertReject(t, &spec.File{Module: "t0702", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "ui", Ret: namedT("Unit"),
			Body: []spec.Stmt{&spec.ExprStmt{Expr: call("mount", intLit("32", ""), intLit("32", "")), Span: sp(1)}}, Span: sp(1),
		}}}, spec.CompactProfile(), spec.ErrBudget)

		// T07-10: compose_patch(1->2, 3->4) -> F4-SCOPE
		assertReject(t, &spec.File{Module: "t0710", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_patch",
			Args: []spec.FieldAST{
				{Name: "p1", Type: namedT("Patch", argRaw("S"), argRaw("R1"), argRaw("R2"), argT(namedT("Bool")))},
				{Name: "p2", Type: namedT("Patch", argRaw("S"), argRaw("R3"), argRaw("R4"), argT(namedT("Bool")))},
			},
			Ret:  namedT("Patch", argRaw("S"), argRaw("R1"), argRaw("R4"), argT(namedT("Bool"))),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("compose_patch", ident("p1"), ident("p2")), Span: sp(1)}}, Span: sp(1),
		}}}, prof, spec.ErrScope)

		// T08-01, T08-02, T08-03: Advice Recommend(0, line) admit, Recommend(101) F4-BOUND, Decline(0, line) F4-TYPE
		advDecls := []spec.Decl{
			&spec.TypeDecl{Name: "Score", Body: namedT("Range", argN("0"), argN("100")), Span: sp(1)},
			&spec.TypeDecl{Opaque: true, Name: "Line", Body: namedT("Utf8", argN("1"), argN("1024")), Derives: []string{"Data"}, Span: sp(2)},
			&spec.ChoiceDecl{Name: "Advice", Variants: []spec.VariantAST{
				{Name: "Recommend", Payload: []spec.PayloadAST{{Name: "score", Type: namedT("Score")}, {Name: "brief", Type: namedT("Line")}}, Span: sp(3)},
				{Name: "Decline", Payload: []spec.PayloadAST{{Name: "reason", Type: namedT("Line")}}, Span: sp(4)},
			}, Span: sp(3)},
		}
		assertAdmit(t, &spec.File{Module: "t0801", Decls: append(append([]spec.Decl(nil), advDecls...), &spec.RefrainDecl{
			Name: "ok0", Ret: namedT("Advice"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("Recommend", intLit("0", ""), call("line", &spec.StringLitExpr{Value: "ok", Span: sp(5)})), Span: sp(5)}}, Span: sp(5),
		})}, prof)
		assertReject(t, &spec.File{Module: "t0802", Decls: append(append([]spec.Decl(nil), advDecls...), &spec.RefrainDecl{
			Name: "bad101", Ret: namedT("Advice"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("Recommend", intLit("101", ""), call("line", &spec.StringLitExpr{Value: "hi", Span: sp(5)})), Span: sp(5)}}, Span: sp(5),
		})}, prof, spec.ErrBound)
		assertReject(t, &spec.File{Module: "t0803", Decls: append(append([]spec.Decl(nil), advDecls...), &spec.RefrainDecl{
			Name: "bad_dec", Ret: namedT("Advice"),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("Decline", intLit("0", ""), call("line", &spec.StringLitExpr{Value: "no", Span: sp(5)})), Span: sp(5)}}, Span: sp(5),
		})}, prof, spec.ErrType)

		// T08-07 (D=342 -> 65536 admit) vs T08-08 (D=343 -> 65728 F4-BUDGET)
		hedgeRet := namedT("Result",
			argT(&spec.ExistsTypeExpr{
				Binder: binder("P", "Scope"),
				Body:   namedT("Reservation", argRaw("P"), argN("65536")),
				Span:   sp(1),
			}),
			argT(namedT("Refusal")),
		)
		assertAdmit(t, &spec.File{Module: "t0807", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "hedge_ok", Ret: hedgeRet,
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("plan_hedge", intLit("63", ""), intLit("3", ""), intLit("342", "")), Span: sp(1)}}, Span: sp(1),
		}}}, prof)
		assertReject(t, &spec.File{Module: "t0808", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "hedge_bad", Ret: hedgeRet,
			Body: []spec.Stmt{&spec.ReturnStmt{Value: call("plan_hedge", intLit("63", ""), intLit("3", ""), intLit("343", "")), Span: sp(1)}}, Span: sp(1),
		}}}, prof, spec.ErrBudget)
	})
}

type recordingCodecs struct {
	fakeCodecs
	registered map[string]bool
	calls      int
}

func (r *recordingCodecs) RegisterModule(mod *spec.ModuleIR) {
	r.calls++
	if r.registered == nil {
		r.registered = map[string]bool{}
	}
	for _, rd := range mod.Records {
		r.registered[rd.ID.Name] = true
	}
	for _, ch := range mod.Choices {
		r.registered[ch.ID.Name] = true
	}
}

func (r *recordingCodecs) DerivePacked1(t spec.Type, carrier string, span spec.Span) (spec.CodecDescriptor, *spec.Diag) {
	if nm, ok := unwrapNoLabel(t).(*spec.TNominal); ok && !r.registered[nm.ID.Name] {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "unregistered nominal %s", nm.ID.Name)
	}
	return r.fakeCodecs.DerivePacked1(t, carrier, span)
}

func TestStage4CoreFixes(t *testing.T) {
	prof := spec.DefaultProfile()

	// 1. T06-09: same-module nominals are registered with Codecs before DerivePacked1.
	t.Run("register_module_codecs_before_derive", func(t *testing.T) {
		f := &spec.File{
			Module: "t0609_reg",
			Decls: []spec.Decl{
				&spec.RecordDecl{Name: "Door", Fields: []spec.FieldAST{{Name: "open", Type: namedT("Bool")}}, Span: sp(1)},
				&spec.RefrainDecl{
					Name: "mk",
					Ret:  namedT("Codec", argT(namedT("Door")), argT(namedT("Glyph", argN("16"))), argN("1"), argN("16")),
					Body: []spec.Stmt{&spec.ReturnStmt{Value: callT("derive_packed1", []spec.StaticArgAST{argT(namedT("Door"))}), Span: sp(2)}},
					Span: sp(2),
				},
			},
		}
		rc := &recordingCodecs{}
		deps := testDeps()
		deps.Codecs = rc
		mod, diags := Check(f, deps, prof)
		if diags.HasErrors() {
			t.Fatalf("expected Check admit with registered Door, got:\n%s", diags.Error())
		}
		if rc.calls == 0 || !rc.registered["Door"] {
			t.Fatalf("expected RegisterModule to register Door, calls=%d registered=%v", rc.calls, rc.registered)
		}
		// Recheck with a fresh registry must also call RegisterModule before deriving.
		rc2 := &recordingCodecs{}
		deps2 := testDeps()
		deps2.Codecs = rc2
		if rd := Recheck(mod, deps2, prof); rd.HasErrors() {
			t.Fatalf("expected Recheck admit with fresh registry, got:\n%s", rd.Error())
		}
		if !rc2.registered["Door"] {
			t.Fatalf("expected Recheck to register Door")
		}
	})

	// 2 & 3. Empty surface DescID and TTicket.{ID,From,To} match synthesized values;
	// distinct non-empty values MUST still fail in both unify and alphaEqualType.
	t.Run("codec_preserved_and_ticket_identity_matching", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		g16 := &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16}
		cEmpty := &spec.TCodec{Elem: boolTy, Alphabet: g16, Low: spec.NatConst(1), High: spec.NatConst(1)}
		cA := &spec.TCodec{Elem: boolTy, Alphabet: g16, Low: spec.NatConst(1), High: spec.NatConst(1), DescID: "aaa"}
		cB := &spec.TCodec{Elem: boolTy, Alphabet: g16, Low: spec.NatConst(1), High: spec.NatConst(1), DescID: "bbb"}
		if !alphaEqualType(cEmpty, cA) || !alphaEqualType(cA, cEmpty) || !alphaEqualType(cA, cA) {
			t.Fatalf("expected empty TCodec.DescID to match non-empty in alphaEqualType")
		}
		if alphaEqualType(cA, cB) {
			t.Fatalf("expected distinct non-empty TCodec.DescID to fail alphaEqualType")
		}
		// Symmetric public TLabeled wrapper must also match empty DescID.
		if !alphaEqualType(cA, &spec.TLabeled{Inner: cEmpty, Label: spec.PublicLabel()}) {
			t.Fatalf("expected TCodec to match public-labeled TCodec with empty DescID")
		}

		pEmpty := &spec.TPreserved{Elem: boolTy}
		pA := &spec.TPreserved{Elem: boolTy, DescID: "aaa"}
		pB := &spec.TPreserved{Elem: boolTy, DescID: "bbb"}
		if !alphaEqualType(pEmpty, pA) || !alphaEqualType(pA, pEmpty) {
			t.Fatalf("expected empty TPreserved.DescID to match non-empty in alphaEqualType")
		}
		if alphaEqualType(pA, pB) {
			t.Fatalf("expected distinct non-empty TPreserved.DescID to fail alphaEqualType")
		}

		tEmpty := &spec.TTicket{Mesh: "M", Payload: boolTy}
		tSynth := &spec.TTicket{Mesh: "M", ID: "tkt#1", From: "alice", To: "bob", Payload: boolTy}
		tDiffID := &spec.TTicket{Mesh: "M", ID: "tkt#2", From: "alice", To: "bob", Payload: boolTy}
		tDiffFrom := &spec.TTicket{Mesh: "M", ID: "tkt#1", From: "eve", To: "bob", Payload: boolTy}
		tDiffTo := &spec.TTicket{Mesh: "M", ID: "tkt#1", From: "alice", To: "eve", Payload: boolTy}
		if !alphaEqualType(tEmpty, tSynth) || !alphaEqualType(tSynth, tEmpty) || !alphaEqualType(tSynth, tSynth) {
			t.Fatalf("expected empty TTicket.{ID,From,To} to match synthesized TTicket in alphaEqualType")
		}
		chk := newChecker(&spec.File{Module: "tkt"}, testDeps(), prof)
		se := newStaticEnv(nil)
		if d := chk.unify(tEmpty, tSynth, se, nil, sp(1)); d != nil {
			t.Fatalf("expected empty TTicket fields to unify with synthesized, got %s", d)
		}
		for _, pair := range []struct {
			name string
			rhs  *spec.TTicket
		}{
			{"ID", tDiffID},
			{"From", tDiffFrom},
			{"To", tDiffTo},
		} {
			if alphaEqualType(tSynth, pair.rhs) {
				t.Fatalf("expected distinct non-empty TTicket.%s to fail alphaEqualType", pair.name)
			}
			if d := chk.unify(tSynth, pair.rhs, se, nil, sp(1)); d == nil || d.Code != spec.ErrScope {
				t.Fatalf("expected distinct non-empty TTicket.%s to fail unify with F4-SCOPE, got %v", pair.name, d)
			}
		}
	})

	// 4. T04-02: Once closure settling linear Ticket across if/else and match arms,
	// vs rejecting omitted arm and rejecting outer reuse after capture.
	t.Run("once_closure_branch_capture_and_companions", func(t *testing.T) {
		mkFile := func(name string, stmts []spec.Stmt, extra []spec.Stmt) *spec.File {
			body := []spec.Stmt{
				&spec.BindStmt{
					Pattern: &spec.VarPat{Name: "cb"},
					Value:   &spec.ClosureExpr{Once: true, Ret: namedT("Unit"), Stmts: stmts, Span: sp(2)},
					Span:    sp(2),
				},
			}
			body = append(body, extra...)
			body = append(body, &spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(6)}, Span: sp(6)})
			return &spec.File{
				Module: name,
				Decls: []spec.Decl{&spec.RefrainDecl{
					Name: "f",
					Args: []spec.FieldAST{
						{Name: "flag", Type: namedT("Bool")},
						{Name: "t", Type: namedT("Ticket")},
					},
					Ret:     namedT("Unit"),
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
					Body:    body,
					Span:    sp(1),
				}},
			}
		}
		settle := &spec.BindStmt{Pattern: &spec.WildPat{Span: sp(3)}, Value: call("await", ident("t")), Span: sp(3)}
		invoke := &spec.ExprStmt{Expr: call("cb"), Span: sp(5)}

		// Both if/else arms settle t -> admit.
		assertAdmit(t, mkFile("t0402_if_ok", []spec.Stmt{
			&spec.IfStmt{Cond: ident("flag"), Then: []spec.Stmt{settle}, Else: []spec.Stmt{settle}, Span: sp(3)},
			&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(4)}, Span: sp(4)},
		}, []spec.Stmt{invoke}), prof)

		// Both match arms settle t -> admit.
		assertAdmit(t, mkFile("t0402_match_ok", []spec.Stmt{
			&spec.ExprStmt{
				Expr: &spec.MatchExpr{
					Scrutinees: []spec.Expr{ident("flag")},
					Arms: []spec.MatchArm{
						{Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}}, Stmts: []spec.Stmt{settle}, Span: sp(3)},
						{Patterns: []spec.Pattern{&spec.WildPat{Span: sp(3)}}, Stmts: []spec.Stmt{settle}, Span: sp(3)},
					},
					Span: sp(3),
				},
				Span: sp(3),
			},
			&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(4)}, Span: sp(4)},
		}, []spec.Stmt{invoke}), prof)

		// Match arm omitting settle leaves t inconsistent -> F4-USE.
		assertReject(t, mkFile("t0402_match_missing_arm", []spec.Stmt{
			&spec.ExprStmt{
				Expr: &spec.MatchExpr{
					Scrutinees: []spec.Expr{ident("flag")},
					Arms: []spec.MatchArm{
						{Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}}, Stmts: []spec.Stmt{settle}, Span: sp(3)},
						{Patterns: []spec.Pattern{&spec.WildPat{Span: sp(3)}}, Body: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
					},
					Span: sp(3),
				},
				Span: sp(3),
			},
			&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(4)}, Span: sp(4)},
		}, []spec.Stmt{invoke}), prof, spec.ErrUse)

		// Companion: omitting else leaves t unsettled -> F4-USE.
		assertReject(t, mkFile("t0402_if_missing_else", []spec.Stmt{
			&spec.IfStmt{Cond: ident("flag"), Then: []spec.Stmt{settle}, Span: sp(3)},
			&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(4)}, Span: sp(4)},
		}, []spec.Stmt{invoke}), prof, spec.ErrUse)

		// Outer reuse after Once capture -> F4-USE.
		assertReject(t, mkFile("t0402_outer_reuse", []spec.Stmt{
			&spec.IfStmt{Cond: ident("flag"), Then: []spec.Stmt{settle}, Else: []spec.Stmt{settle}, Span: sp(3)},
			&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(4)}, Span: sp(4)},
		}, []spec.Stmt{settle, invoke}), prof, spec.ErrUse)
	})

	// 5. elabList wraps strictly narrower unannotated elements in label-preserving IRCoerce.
	t.Run("elab_list_widening_preserves_label", func(t *testing.T) {
		f := &spec.File{
			Module: "t0526_list",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "widen",
				Args: []spec.FieldAST{
					{Name: "secret", Type: &spec.LabeledTypeExpr{Inner: namedT("Range", argN("1"), argN("1")), Label: spec.LabelAST{Readers: []string{"alice"}}, Span: sp(1)}},
				},
				Ret: namedT("Unit"),
				Body: []spec.Stmt{
					&spec.BindStmt{
						Pattern: &spec.VarPat{Name: "xs"},
						Value:   &spec.ListExpr{Elems: []spec.Expr{ident("secret"), intLit("2", "")}, Span: sp(2)},
						Span:    sp(2),
					},
					&spec.BindStmt{
						Pattern: &spec.VarPat{Name: "opts"},
						Value: &spec.ListExpr{Elems: []spec.Expr{
							call("Some", &spec.StringLitExpr{Value: "abc", Span: sp(3)}),
							call("Some", &spec.StringLitExpr{Value: "", Span: sp(3)}),
						}, Span: sp(3)},
						Span: sp(3),
					},
					&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(4)}, Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		mod := assertAdmit(t, f, prof)
		letXS, ok := mod.Refrains[0].Body.(*spec.IRLet)
		if !ok {
			t.Fatalf("expected IRLet for xs, got %T", mod.Refrains[0].Body)
		}
		lst, ok := letXS.Value.(*spec.IRList)
		if !ok || len(lst.Elems) != 2 {
			t.Fatalf("expected 2-elem IRList, got %T", letXS.Value)
		}
		co, ok := lst.Elems[0].(*spec.IRCoerce)
		if !ok {
			t.Fatalf("expected IRCoerce wrapping narrower secret element, got %T", lst.Elems[0])
		}
		_, toLbl := spec.UnwrapLabel(co.To)
		if toLbl.Kind == spec.LabelPublic || !strings.Contains(toLbl.String(), "alice") {
			t.Fatalf("expected IRCoerce.To to preserve alice label, got %s", toLbl)
		}
	})

	// 6. elabPositionalRecordCtor seeds generic params from expected type for empty/polymorphic fields.
	t.Run("positional_generic_record_ctor_seeded_from_expected", func(t *testing.T) {
		decls := []spec.Decl{
			&spec.TypeDecl{Opaque: true, Name: "Line", Body: namedT("Utf8", argN("1"), argN("64")), Derives: []string{"Data"}, Span: sp(1)},
			&spec.ChoiceDecl{
				Name:   "Verdict",
				Params: []spec.BinderAST{binder("T", "Data")},
				Variants: []spec.VariantAST{
					{Name: "Grant", Payload: []spec.PayloadAST{{Name: "val", Type: namedT("T")}}, Span: sp(2)},
				},
				Span: sp(2),
			},
			&spec.RecordDecl{
				Name:   "Ruling",
				Params: []spec.BinderAST{binder("T", "Data")},
				Fields: []spec.FieldAST{
					{Name: "verdict", Type: namedT("Verdict", argT(namedT("T")))},
					{Name: "reason", Type: namedT("Line")},
					{Name: "notes", Type: namedT("Window", argT(namedT("T")), argN("4"))},
				},
				Span: sp(3),
			},
		}
		okDecls := append(append([]spec.Decl(nil), decls...), &spec.RefrainDecl{
			Name: "ok_ruling",
			Ret:  namedT("Ruling", argT(namedT("Bool"))),
			Body: []spec.Stmt{&spec.ReturnStmt{
				Value: call("Ruling", call("Grant", &spec.BoolLitExpr{Value: true}), call("line", &spec.StringLitExpr{Value: "ok", Span: sp(4)}), &spec.ListExpr{Span: sp(4)}),
				Span:  sp(4),
			}},
			Span: sp(4),
		}, &spec.RefrainDecl{
			Name: "ok_poly_ruling",
			Ret:  namedT("Ruling", argT(namedT("Option", argT(namedT("Bool"))))),
			Body: []spec.Stmt{&spec.ReturnStmt{
				Value: call("Ruling", call("Grant", ident("None")), call("line", &spec.StringLitExpr{Value: "ok", Span: sp(5)}), &spec.ListExpr{Span: sp(5)}),
				Span:  sp(5),
			}},
			Span: sp(5),
		})
		assertAdmit(t, &spec.File{Module: "pos_rec_ok", Decls: okDecls}, prof)

		// Nearest negative exception: wrong element type in positional field -> F4-TYPE.
		badDecls := append(append([]spec.Decl(nil), decls...), &spec.RefrainDecl{
			Name: "bad_ruling",
			Ret:  namedT("Ruling", argT(namedT("Bool"))),
			Body: []spec.Stmt{&spec.ReturnStmt{
				Value: call("Ruling", call("Grant", &spec.BoolLitExpr{Value: true}), call("line", &spec.StringLitExpr{Value: "ok", Span: sp(6)}), &spec.ListExpr{Elems: []spec.Expr{intLit("1", "")}, Span: sp(6)}),
				Span:  sp(6),
			}},
			Span: sp(6),
		})
		assertReject(t, &spec.File{Module: "pos_rec_bad", Decls: badDecls}, prof, spec.ErrType)

		// Unannotated empty list with no expected type -> F4-INFER.
		unannDecls := append(append([]spec.Decl(nil), decls...), &spec.RefrainDecl{
			Name: "unann_ruling",
			Ret:  namedT("Unit"),
			Body: []spec.Stmt{
				&spec.BindStmt{
					Pattern: &spec.VarPat{Name: "r"},
					Value:   call("Ruling", call("Grant", ident("None")), call("line", &spec.StringLitExpr{Value: "ok", Span: sp(7)}), &spec.ListExpr{Span: sp(7)}),
					Span:    sp(7),
				},
				&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(8)}, Span: sp(8)},
			},
			Span: sp(7),
		})
		assertReject(t, &spec.File{Module: "pos_rec_unann", Decls: unannDecls}, prof, spec.ErrInfer)
	})

	// 7. Shadowed binding in surviving branch must not leak val# facts onto outer binding.
	t.Run("recheck_branch_fact_shadowing_guard", func(t *testing.T) {
		r := newRechecker(&spec.ModuleIR{}, testDeps(), prof)
		dst := newRecheckEnv(spec.PureEffects(), &spec.TPrim{Kind: spec.PrimUnit})
		r.bindRecheckVar(dst, "n", &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(10)}, "", sp(1))
		dead := dst.clone()
		dead.unreachable = true
		alive := dst.clone()
		r.bindRecheckVar(alive, "n", &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(5), High: spec.NatConst(5)}, "", sp(2))
		r.mergeRecheckBranches(dst, dead, alive, sp(2))
		leaked := spec.CEq(spec.NatVar("val#n"), spec.NatConst(5)).String()
		if dst.factSet[leaked] {
			t.Fatalf("shadowed branch fact %q leaked into outer env", leaked)
		}
	})

	// 8 & 9. Codec & cost tampering rejected with F4-PROOF; nil deps.Codecs handled cleanly.
	t.Run("recheck_codec_cost_tampering_and_nil_codecs", func(t *testing.T) {
		deps := testDeps()
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		g16 := &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16}

		// Forged derive_packed1 TCodec.DescID and inverted CodecDescs bounds -> F4-PROOF.
		desc, diag := deps.Codecs.DerivePacked1(boolTy, "nibbles", sp(1))
		if diag != nil {
			t.Fatal(diag)
		}
		mkCodecMod := func(descID string, minU, maxU uint64, dig string) *spec.ModuleIR {
			cd := desc
			cd.MinUnits = minU
			cd.MaxUnits = maxU
			cd.Digest = dig
			return &spec.ModuleIR{
				Module:     "codec_tamper",
				Profile:    prof,
				CodecDescs: []spec.CodecDescriptor{cd},
				Refrains: []spec.RefrainIR{{
					Name: "c",
					Ret:  &spec.TCodec{Elem: boolTy, Alphabet: g16, Low: spec.NatConst(desc.MinUnits), High: spec.NatConst(desc.MaxUnits)},
					Cost: spec.CostSummary{Cumulative: map[string]*big.Int{"steps": big.NewInt(100)}, Depth: 1},
					Body: &spec.IRPrim{
						Op:       "derive_packed1",
						TypeArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindType}, Type: boolTy}},
						Type:     &spec.TCodec{Elem: boolTy, Alphabet: g16, Low: spec.NatConst(desc.MinUnits), High: spec.NatConst(desc.MaxUnits), DescID: descID},
						Span:     sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkCodecMod(desc.Digest, desc.MinUnits, desc.MaxUnits, desc.Digest), deps, prof); rd.HasErrors() {
			t.Fatalf("expected valid codec module to pass, got: %s", rd.Error())
		}
		if rd := Recheck(mkCodecMod(strings.Repeat("f", 64), desc.MinUnits, desc.MaxUnits, desc.Digest), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on forged TCodec.DescID, got: %s", rd.Error())
		}
		if rd := Recheck(mkCodecMod(desc.Digest, desc.MinUnits, desc.MaxUnits, strings.Repeat("0", 64)), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on forged CodecDescs digest, got: %s", rd.Error())
		}
		if rd := Recheck(mkCodecMod(desc.Digest, 20, 1, desc.Digest), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on inverted CodecDescs bounds, got: %s", rd.Error())
		}
		// nil deps.Codecs must not panic and must still reject inverted bounds.
		nilDeps := deps
		nilDeps.Codecs = nil
		if rd := Recheck(mkCodecMod(desc.Digest, 20, 1, desc.Digest), nilDeps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on inverted bounds with nil Codecs, got: %s", rd.Error())
		}

		// Understated steps and recursive depth/local-cost mismatch -> F4-PROOF.
		playEff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffPlay}}, "")
		underMod := &spec.ModuleIR{
			Module:  "cost_under",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name:    "p",
				Ret:     unitTy,
				Effects: playEff,
				Cost:    spec.CostSummary{Cumulative: map[string]*big.Int{"steps": big.NewInt(0)}, Depth: 1},
				Body:    &spec.IRPrim{Op: "play_cue", Effects: playEff, Type: unitTy, Span: sp(2)},
				Span:    sp(1),
			}},
		}
		if rd := Recheck(underMod, deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on understated steps, got: %s", rd.Error())
		}

		d := uint64(5)
		recMod := &spec.ModuleIR{
			Module:  "cost_rec",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name:        "r",
				Args:        []spec.ParamIR{{Name: "b", Type: boolTy}},
				Ret:         boolTy,
				IsRecursive: true,
				Depth:       &d,
				LocalCost:   10,
				Branching:   1,
				Fallback:    1,
				Cost:        spec.CostSummary{Cumulative: map[string]*big.Int{"steps": big.NewInt(3)}, Depth: 0},
				Body: &spec.IRIf{
					Cond: &spec.IRCopy{Name: "b", Type: boolTy},
					Then: &spec.IRApply{FnName: "r", Args: []spec.ExprIR{&spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy}}, Type: boolTy},
					Else: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy},
					Type: boolTy,
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(recMod, deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on understated recursive Cost, got: %s", rd.Error())
		}
	})
}

func TestAcyclicImportsAndIncrementalCache(t *testing.T) {
	prof := spec.DefaultProfile()
	deps := testDeps()

	mkLib := func(raw string, usedRetHigh, unusedRetHigh, bodyConst string) *spec.File {
		return &spec.File{
			Module: "pkg/lib",
			Source: spec.NewSourceFile("pkg/lib.fari", []byte(raw)),
			Decls: []spec.Decl{
				&spec.TypeDecl{Export: true, Name: "Score", Body: namedT("Range", argN("0"), argN("100")), Span: sp(1)},
				&spec.RecordDecl{Export: true, Name: "Item", Fields: []spec.FieldAST{
					{Name: "score", Type: namedT("Score")},
					{Name: "active", Type: namedT("Bool")},
				}, Span: sp(2)},
				&spec.ChoiceDecl{Export: true, Name: "Flag", Variants: []spec.VariantAST{
					{Name: "Up", Span: sp(3)},
					{Name: "Down", Span: sp(3)},
				}, Span: sp(3)},
				&spec.RefrainDecl{
					Export: true,
					Name:   "used_fn",
					Args:   []spec.FieldAST{{Name: "x", Type: namedT("Range", argN("0"), argN("10"))}},
					Ret:    namedT("Range", argN("0"), argN(usedRetHigh)),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit(bodyConst, ""), Span: sp(4)}},
					Span:   sp(4),
				},
				&spec.RefrainDecl{
					Export: true,
					Name:   "unused_fn",
					Ret:    namedT("Range", argN("0"), argN(unusedRetHigh)),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit("1", ""), Span: sp(5)}},
					Span:   sp(5),
				},
				&spec.RefrainDecl{
					Export: false,
					Name:   "secret_fn",
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(6)}, Span: sp(6)}},
					Span:   sp(6),
				},
			},
		}
	}

	mkApp := func(raw, hash string) *spec.File {
		return &spec.File{
			Module: "app/main",
			Source: spec.NewSourceFile("app/main.fari", []byte(raw)),
			Decls: []spec.Decl{
				&spec.ImportDecl{Path: "pkg/lib", Alias: "lib", Hash: hash, Span: sp(1)},
				&spec.RefrainDecl{
					Export: true,
					Name:   "run",
					Args:   []spec.FieldAST{{Name: "it", Type: namedT("Item")}},
					Ret:    namedT("Range", argN("0"), argN("20")),
					Body: []spec.Stmt{
						&spec.BindStmt{
							Pattern: &spec.VarPat{Name: "f", Span: sp(2)},
							Value:   &spec.FieldAccessExpr{Target: ident("lib"), Field: "Up", Span: sp(2)},
							Span:    sp(2),
						},
						&spec.ReturnStmt{
							Value: &spec.CallExpr{
								Callee: &spec.FieldAccessExpr{Target: ident("lib"), Field: "used_fn", Span: sp(3)},
								Args:   []spec.Expr{intLit("5", "")},
								Span:   sp(3),
							},
							Span: sp(3),
						},
					},
					Span: sp(2),
				},
			},
		}
	}

	// 1. Acyclic multi-module resolution + Recheck + per-decl incremental cache.
	cache := NewDeclInterfaceCache()
	libV1 := mkLib("lib-v1", "20", "10", "3")
	appV1 := mkApp("app-v1", "")
	files := map[string]*spec.File{"pkg/lib": libV1}

	mod1, diags := CheckWithImports(appV1, deps, prof, MapModuleResolver(files), cache)
	if diags.HasErrors() {
		t.Fatalf("CheckWithImports initial failed: %s", diags.Error())
	}
	if rdiags := Recheck(mod1, deps, prof); rdiags.HasErrors() {
		t.Fatalf("Recheck on multi-module output failed: %s", rdiags.Error())
	}
	st1 := cache.Stats()
	if st1.Hits != 0 || st1.Misses != 2 {
		t.Fatalf("expected 0 hits / 2 misses after cold run, got %+v", st1)
	}

	// Identical re-check hits cache for both lib and app.
	mod2, diags := CheckWithImports(appV1, deps, prof, MapModuleResolver(files), cache)
	if diags.HasErrors() || mod2 != mod1 {
		t.Fatalf("expected exact cached module hit, err=%v", diags)
	}
	st2 := cache.Stats()
	if st2.Hits != 2 || st2.Misses != 2 {
		t.Fatalf("expected 2 hits / 2 misses after warm run, got %+v", st2)
	}

	findRefrainReturnUint := func(t *testing.T, mod *spec.ModuleIR, refName string) uint64 {
		t.Helper()
		for _, r := range mod.Refrains {
			if r.Name != refName {
				continue
			}
			var findConst func(spec.ExprIR) (uint64, bool)
			findConst = func(ir spec.ExprIR) (uint64, bool) {
				switch e := ir.(type) {
				case *spec.IRConst:
					if e.Kind == spec.ConstInt {
						return e.Uint, true
					}
				case *spec.IRReturn:
					return findConst(e.Value)
				case *spec.IRCoerce:
					return findConst(e.Value)
				case *spec.IRSeq:
					for i := len(e.Steps) - 1; i >= 0; i-- {
						if v, ok := findConst(e.Steps[i]); ok {
							return v, true
						}
					}
				}
				return 0, false
			}
			if v, ok := findConst(r.Body); ok {
				return v
			}
			t.Fatalf("refrain %q in %q did not contain expected IRConst(ConstInt) body: %T", refName, mod.Module, r.Body)
		}
		t.Fatalf("refrain %q not found in module %q", refName, mod.Module)
		return 0
	}

	if got := findRefrainReturnUint(t, mod1, "pkg/lib::used_fn"); got != 3 {
		t.Fatalf("expected embedded pkg/lib::used_fn to return 3 initially, got %d", got)
	}

	// Edit lib's comment AND signature of UNUSED unused_fn (keeping used_fn body = 3):
	// lib re-checks (miss+invalidation), while app MUST HIT cache with exact pointer reuse!
	files["pkg/lib"] = mkLib("lib-v2-comment-and-unused", "20", "99", "3")
	mod2b, diags := CheckWithImports(appV1, deps, prof, MapModuleResolver(files), cache)
	if diags.HasErrors() || mod2b != mod1 {
		t.Fatalf("expected exact app cache hit when only lib comment/unused decl changed, err=%v", diags)
	}
	st2b := cache.Stats()
	if st2b.Hits != 3 || st2b.Misses != 3 || st2b.Invalidations != 1 {
		t.Fatalf("expected lib miss+invalidation & app exact hit (hits=3, misses=3, inv=1), got %+v", st2b)
	}

	// Edit ONLY used_fn's body (3 -> 7) while keeping its interface digest unchanged:
	// lib re-checks, app hits cache via embedding refresh (no Passes 1-3 recheck) and
	// MUST return a fresh ModuleIR carrying `return 7` matching a clean build (never stale `3`)!
	files["pkg/lib"] = mkLib("lib-v3-used-body-changed", "20", "99", "7")
	mod3, diags := CheckWithImports(appV1, deps, prof, MapModuleResolver(files), cache)
	if diags.HasErrors() {
		t.Fatalf("CheckWithImports after body-only edit failed: %s", diags.Error())
	}
	if mod3 == mod1 {
		t.Fatalf("body-only edit of used import must refresh embedded ModuleIR, not return stale mod1")
	}
	if rdiags := Recheck(mod3, deps, prof); rdiags.HasErrors() {
		t.Fatalf("Recheck on refreshed multi-module output failed: %s", rdiags.Error())
	}
	if got := findRefrainReturnUint(t, mod3, "pkg/lib::used_fn"); got != 7 {
		t.Fatalf("refreshed app ModuleIR still carries stale body %d, want 7", got)
	}
	if got := findRefrainReturnUint(t, mod1, "pkg/lib::used_fn"); got != 3 {
		t.Fatalf("previous mod1 was mutated by refresh: got %d, want 3", got)
	}
	st3 := cache.Stats()
	if st3.Hits != 4 || st3.Misses != 4 || st3.Invalidations != 2 {
		t.Fatalf("expected lib miss+invalidation & app refresh-hit (hits=4, misses=4, inv=2), got %+v", st3)
	}
	// Repeat identical check -> exact pointer hit against refreshed mod3.
	mod3b, diags := CheckWithImports(appV1, deps, prof, MapModuleResolver(files), cache)
	if diags.HasErrors() || mod3b != mod3 {
		t.Fatalf("expected exact cached pointer hit after refresh, err=%v", diags)
	}

	// Edit used_fn's exported return bound (20 -> 15): app MUST invalidate and recheck!
	files["pkg/lib"] = mkLib("lib-v4-used-sig-changed", "15", "99", "7")
	mod4, diags := CheckWithImports(appV1, deps, prof, MapModuleResolver(files), cache)
	if diags.HasErrors() || mod4 == mod3 {
		t.Fatalf("expected app invalidation + fresh ModuleIR when used_fn interface changed, err=%v", diags)
	}
	if rdiags := Recheck(mod4, deps, prof); rdiags.HasErrors() {
		t.Fatalf("Recheck on invalidated rebuild failed: %s", rdiags.Error())
	}
	st4 := cache.Stats()
	if st4.Invalidations != 4 || st4.Misses != 6 {
		t.Fatalf("expected both lib & app invalidations (misses=6, inv=4), got %+v", st4)
	}

	// 2. Locked hash matching InterfaceDigest admits; wrong locked hash rejects with F4-PROOF.
	libMod, libDiags := Check(files["pkg/lib"], deps, prof)
	if libDiags.HasErrors() {
		t.Fatalf("lib check failed: %s", libDiags.Error())
	}
	if _, diags := CheckWithImports(mkApp("app-locked-ok", libMod.Interface.InterfaceDigest), deps, prof, MapModuleResolver(files), nil); diags.HasErrors() {
		t.Fatalf("locked hash matching InterfaceDigest should admit, got: %s", diags.Error())
	}
	if _, diags := CheckWithImports(mkApp("app-locked-bad", strings.Repeat("0", 64)), deps, prof, MapModuleResolver(files), nil); !diags.HasCode(spec.ErrProof) {
		t.Fatalf("mismatched locked hash should emit F4-PROOF, got: %s", diags.Error())
	}

	// 3. Accessing non-exported declaration via module alias rejects with F4-AUTH.
	privApp := &spec.File{
		Module: "app/priv",
		Decls: []spec.Decl{
			&spec.ImportDecl{Path: "pkg/lib", Alias: "lib", Span: sp(1)},
			&spec.RefrainDecl{
				Name: "leak",
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.ReturnStmt{Value: &spec.CallExpr{Callee: &spec.FieldAccessExpr{Target: ident("lib"), Field: "secret_fn", Span: sp(2)}, Span: sp(2)}, Span: sp(2)},
				},
				Span: sp(2),
			},
		},
	}
	if _, diags := CheckWithImports(privApp, deps, prof, MapModuleResolver(files), nil); !diags.HasCode(spec.ErrAuth) {
		t.Fatalf("calling non-exported symbol should emit F4-AUTH, got: %s", diags.Error())
	}

	// 4. Cyclic imports (A -> B -> A and A -> A) reject with F4-RECUR.
	cycA := &spec.File{
		Module: "cyc/a",
		Decls:  []spec.Decl{&spec.ImportDecl{Path: "cyc/b", Span: sp(1)}},
	}
	cycB := &spec.File{
		Module: "cyc/b",
		Decls:  []spec.Decl{&spec.ImportDecl{Path: "cyc/a", Span: sp(1)}},
	}
	if _, diags := CheckWithImports(cycA, deps, prof, MapModuleResolver(map[string]*spec.File{"cyc/a": cycA, "cyc/b": cycB}), nil); !diags.HasCode(spec.ErrRecur) {
		t.Fatalf("cyclic A->B->A import must emit F4-RECUR, got: %s", diags.Error())
	}

	// 5. Standalone single-file Check still admits external imports without resolver,
	// while rejecting self-import (F4-RECUR) and duplicate imports (F4-TYPE).
	standaloneOK := &spec.File{
		Module: "solo",
		Decls: []spec.Decl{
			&spec.ImportDecl{Path: "std/prelude", Alias: "pre", Span: sp(1)},
			&spec.RefrainDecl{Name: "id", Args: []spec.FieldAST{{Name: "b", Type: namedT("Bool")}}, Ret: namedT("Bool"), Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("b"), Span: sp(2)}}, Span: sp(2)},
		},
	}
	assertAdmit(t, standaloneOK, prof)
	standaloneSelf := &spec.File{
		Module: "solo",
		Decls:  []spec.Decl{&spec.ImportDecl{Path: "solo", Span: sp(1)}},
	}
	assertReject(t, standaloneSelf, prof, spec.ErrRecur)
	standaloneDup := &spec.File{
		Module: "solo",
		Decls: []spec.Decl{
			&spec.ImportDecl{Path: "std/a", Span: sp(1)},
			&spec.ImportDecl{Path: "std/a", Span: sp(2)},
		},
	}
	assertReject(t, standaloneDup, prof, spec.ErrType)

	// 6. Unqualified name capture must invalidate cache:
	// A imports X then Y and calls unqualified helper() initially exported only by Y.
	// Editing X to add `export refrain helper` MUST invalidate A so it rebinds to X.helper.
	t.Run("unqualified_name_capture_invalidates_cache", func(t *testing.T) {
		capCache := NewDeclInterfaceCache()
		mkX := func(raw string, addHelper bool, retHigh, bodyVal string) *spec.File {
			decls := []spec.Decl{
				&spec.RefrainDecl{
					Export: true,
					Name:   "other",
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit("1", ""), Span: sp(1)}},
					Span:   sp(1),
				},
			}
			if addHelper {
				decls = append(decls, &spec.RefrainDecl{
					Export: true,
					Name:   "helper",
					Ret:    namedT("Range", argN("0"), argN(retHigh)),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit(bodyVal, ""), Span: sp(2)}},
					Span:   sp(2),
				})
			}
			return &spec.File{
				Module: "cap/x",
				Source: spec.NewSourceFile("cap/x.fari", []byte(raw)),
				Decls:  decls,
			}
		}
		fileY := &spec.File{
			Module: "cap/y",
			Source: spec.NewSourceFile("cap/y.fari", []byte("y-v1")),
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Export: true,
					Name:   "helper",
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit("2", ""), Span: sp(1)}},
					Span:   sp(1),
				},
			},
		}
		fileA := &spec.File{
			Module: "cap/a",
			Source: spec.NewSourceFile("cap/a.fari", []byte("a-v1")),
			Decls: []spec.Decl{
				&spec.ImportDecl{Path: "cap/x", Alias: "x", Span: sp(1)},
				&spec.ImportDecl{Path: "cap/y", Alias: "y", Span: sp(2)},
				&spec.RefrainDecl{
					Export: true,
					Name:   "run",
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: call("helper"), Span: sp(3)}},
					Span:   sp(3),
				},
			},
		}
		capFiles := map[string]*spec.File{
			"cap/x": mkX("x-v1", false, "", ""),
			"cap/y": fileY,
		}
		modY, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(capFiles), capCache)
		if diags.HasErrors() {
			t.Fatalf("initial A check failed: %s", diags.Error())
		}
		// Now X adds `export refrain helper() -> Range<0, 50>`: A must invalidate and reject with F4-BOUND.
		capFiles["cap/x"] = mkX("x-v2-wide-helper", true, "50", "30")
		if _, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(capFiles), capCache); !diags.HasCode(spec.ErrBound) {
			t.Fatalf("expected F4-BOUND after X captures unqualified helper with wider return, got: %v", diags)
		}
		// Now X exports `helper() -> Range<0, 10>` returning 9: A must produce fresh ModuleIR != modY bound to X.helper.
		capFiles["cap/x"] = mkX("x-v3-narrow-helper", true, "10", "9")
		modX, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(capFiles), capCache)
		if diags.HasErrors() {
			t.Fatalf("expected A to admit with X.helper -> Range<0, 10>, got: %s", diags.Error())
		}
		if modX == modY {
			t.Fatalf("stale cache hit: returned Y-bound ModuleIR instead of re-checking with X.helper")
		}
	})

	// 7. Transitive foreign definition change (A -> B -> C) must invalidate A even when
	// B.f()'s signature string `() -> pkg/c.R` is unchanged.
	t.Run("transitive_foreign_decl_invalidation", func(t *testing.T) {
		trCache := NewDeclInterfaceCache()
		mkC := func(raw string, derivesEq bool, linearField bool, unrelatedHigh string) *spec.File {
			var derives []string
			if derivesEq {
				derives = []string{"Eq"}
			}
			fields := []spec.FieldAST{
				{Name: "v", Type: namedT("Range", argN("0"), argN("10"))},
			}
			if linearField {
				fields = append(fields, spec.FieldAST{
					Name: "k",
					Type: &spec.FnTypeExpr{Once: true, Params: []spec.TypeExpr{namedT("Bool")}, Ret: namedT("Bool"), Span: sp(1)},
				})
			}
			return &spec.File{
				Module: "tr/c",
				Source: spec.NewSourceFile("tr/c.fari", []byte(raw)),
				Decls: []spec.Decl{
					&spec.RecordDecl{Export: true, Name: "R", Derives: derives, Fields: fields, Span: sp(1)},
					&spec.RefrainDecl{
						Export: true,
						Name:   "unrelated",
						Ret:    namedT("Range", argN("0"), argN(unrelatedHigh)),
						Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit("1", ""), Span: sp(2)}},
						Span:   sp(2),
					},
				},
			}
		}
		mkB := func(raw string, withLinear bool) *spec.File {
			inits := []spec.RecordFieldInit{{Name: "v", Value: intLit("1", ""), Span: sp(2)}}
			if withLinear {
				inits = append(inits, spec.RecordFieldInit{
					Name: "k",
					Value: &spec.ClosureExpr{
						Once:   true,
						Params: []spec.FieldAST{{Name: "x", Type: namedT("Bool")}},
						Body:   ident("x"),
						Span:   sp(2),
					},
					Span: sp(2),
				})
			}
			return &spec.File{
				Module: "tr/b",
				Source: spec.NewSourceFile("tr/b.fari", []byte(raw)),
				Decls: []spec.Decl{
					&spec.ImportDecl{Path: "tr/c", Alias: "c", Span: sp(1)},
					&spec.RefrainDecl{
						Export: true,
						Name:   "make_r",
						Ret:    namedT("R"),
						Body: []spec.Stmt{
							&spec.ReturnStmt{
								Value: &spec.RecordExpr{TypeName: "R", Fields: inits, Span: sp(2)},
								Span:  sp(2),
							},
						},
						Span: sp(2),
					},
				},
			}
		}
		fileA := &spec.File{
			Module: "tr/a",
			Source: spec.NewSourceFile("tr/a.fari", []byte("a-v1")),
			Decls: []spec.Decl{
				&spec.ImportDecl{Path: "tr/b", Alias: "b", Span: sp(1)},
				&spec.RefrainDecl{
					Export: true,
					Name:   "check_eq",
					Ret:    namedT("Bool"),
					Body: []spec.Stmt{
						&spec.BindStmt{Pattern: &spec.VarPat{Name: "r", Span: sp(2)}, Value: call("make_r"), Span: sp(2)},
						&spec.ReturnStmt{Value: &spec.BinaryExpr{Op: "==", Left: ident("r"), Right: ident("r"), Span: sp(3)}, Span: sp(3)},
					},
					Span: sp(2),
				},
			},
		}
		trFiles := map[string]*spec.File{
			"tr/c": mkC("c-v1", true, false, "10"),
			"tr/b": mkB("b-v1", false),
		}
		mod1, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(trFiles), trCache)
		if diags.HasErrors() {
			t.Fatalf("initial transitive A->B->C check failed: %s", diags.Error())
		}
		if rdiags := Recheck(mod1, deps, prof); rdiags.HasErrors() {
			t.Fatalf("Recheck on transitive A->B->C failed: %s", rdiags.Error())
		}

		// Editing unrelated decl in C keeps B and A cached.
		trFiles["tr/c"] = mkC("c-v2-unrelated", true, false, "99")
		mod2, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(trFiles), trCache)
		if diags.HasErrors() || mod2 != mod1 {
			t.Fatalf("expected A cache hit on unrelated C edit, err=%v", diags)
		}

		// Removing `derives Eq` from C.R leaves B.make_r's signature string identical (`tr/c.R`)
		// and B still admits, but A MUST invalidate and reject with F4-TYPE!
		trFiles["tr/c"] = mkC("c-v3-no-eq", false, false, "99")
		if _, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(trFiles), trCache); !diags.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE after C.R dropped Eq derive (must not be stale cache hit), got: %v", diags)
		}

		// Re-admit with Eq, then change C.R's Use discipline to linear (non-Copy):
		// A uses `r` twice (`r == r`), so A MUST invalidate and reject with F4-USE!
		trFiles["tr/c"] = mkC("c-v4-eq-again", true, false, "99")
		if _, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(trFiles), trCache); diags.HasErrors() {
			t.Fatalf("re-admit with Eq failed: %s", diags.Error())
		}
		trFiles["tr/c"] = mkC("c-v5-linear", false, true, "99")
		trFiles["tr/b"] = mkB("b-v2-linear", true)
		if _, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(trFiles), trCache); !diags.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE after C.R became linear, got: %v", diags)
		}
	})

	// 8. Qualified refrain resolution & collision-safe module-qualified embedding:
	// A imports x then y; x has a PRIVATE `helper` (Bool) & `inner` (Bool),
	// y exports `helper` (Range<0,10> -> Range<0,10>) calling y's private `inner` (with proof),
	// and A ALSO declares its own local `helper` (calling y.helper) and local `inner` (Bool),
	// plus takes `y.helper` as a first-class value!
	t.Run("qualified_refrain_collision_and_recheck", func(t *testing.T) {
		fileX := &spec.File{
			Module: "col/x",
			Source: spec.NewSourceFile("col/x.fari", []byte("col-x-v1")),
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Export: false,
					Name:   "helper",
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(1)}, Span: sp(1)}},
					Span:   sp(1),
				},
				&spec.RefrainDecl{
					Export: false,
					Name:   "inner",
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
					Span:   sp(2),
				},
				&spec.RefrainDecl{
					Export: true,
					Name:   "x_only",
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: call("helper"), Span: sp(3)},},
					Span:   sp(3),
				},
			},
		}
		fileY := &spec.File{
			Module: "col/y",
			Source: spec.NewSourceFile("col/y.fari", []byte("col-y-v1")),
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Export: false,
					Name:   "inner",
					Args:   []spec.FieldAST{{Name: "n", Type: namedT("Range", argN("0"), argN("5"))}},
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body: []spec.Stmt{
						&spec.ReturnStmt{
							Value: &spec.BinaryExpr{Op: "+", Left: ident("n"), Right: intLit("2", ""), Span: sp(1)},
							Span:  sp(1),
						},
					},
					Span: sp(1),
				},
				&spec.RefrainDecl{
					Export: true,
					Name:   "helper",
					Args:   []spec.FieldAST{{Name: "n", Type: namedT("Range", argN("0"), argN("5"))}},
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body: []spec.Stmt{
						&spec.ReturnStmt{
							Value: call("inner", ident("n")),
							Span:  sp(2),
						},
					},
					Span: sp(2),
				},
			},
		}
		fileA := &spec.File{
			Module: "col/a",
			Source: spec.NewSourceFile("col/a.fari", []byte("col-a-v1")),
			Decls: []spec.Decl{
				&spec.ImportDecl{Path: "col/x", Alias: "x", Span: sp(1)},
				&spec.ImportDecl{Path: "col/y", Alias: "y", Span: sp(2)},
				&spec.RefrainDecl{
					Export: false,
					Name:   "inner",
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)}},
					Span:   sp(3),
				},
				// Local `helper` calls `y.helper(4)` — must NOT collide or be flagged as self-recursion!
				&spec.RefrainDecl{
					Export: true,
					Name:   "helper",
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body: []spec.Stmt{
						&spec.ReturnStmt{
							Value: &spec.CallExpr{
								Callee: &spec.FieldAccessExpr{Target: ident("y"), Field: "helper", Span: sp(4)},
								Args:   []spec.Expr{intLit("4", "")},
								Span:   sp(4),
							},
							Span: sp(4),
						},
					},
					Span: sp(4),
				},
				// First-class value reference `let f = y.helper; return f(3)`.
				&spec.RefrainDecl{
					Export: true,
					Name:   "via_first_class",
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body: []spec.Stmt{
						&spec.BindStmt{
							Pattern: &spec.VarPat{Name: "f", Span: sp(5)},
							Value:   &spec.FieldAccessExpr{Target: ident("y"), Field: "helper", Span: sp(5)},
							Span:    sp(5),
						},
						&spec.ReturnStmt{
							Value: call("f", intLit("3", "")),
							Span:  sp(6),
						},
					},
					Span: sp(5),
				},
				// Also call x.x_only() whose body calls x's private `helper` -> both x::helper and y::helper coexist!
				&spec.RefrainDecl{
					Export: true,
					Name:   "call_x_too",
					Ret:    namedT("Bool"),
					Body: []spec.Stmt{
						&spec.ReturnStmt{
							Value: &spec.CallExpr{
								Callee: &spec.FieldAccessExpr{Target: ident("x"), Field: "x_only", Span: sp(7)},
								Span:   sp(7),
							},
							Span: sp(7),
						},
					},
					Span: sp(7),
				},
			},
		}
		colFiles := map[string]*spec.File{"col/x": fileX, "col/y": fileY}
		mod, diags := CheckWithImports(fileA, deps, prof, MapModuleResolver(colFiles), nil)
		if diags.HasErrors() {
			t.Fatalf("qualified collision CheckWithImports failed: %s", diags.Error())
		}
		if rdiags := Recheck(mod, deps, prof); rdiags.HasErrors() {
			t.Fatalf("Recheck on qualified collision module failed: %s", rdiags.Error())
		}
		refs := map[string]spec.RefrainIR{}
		for _, r := range mod.Refrains {
			refs[r.Name] = r
		}
		for _, want := range []string{"helper", "inner", "col/y::helper", "col/y::inner", "col/x::x_only", "col/x::helper"} {
			if _, ok := refs[want]; !ok {
				t.Fatalf("expected refrain %q in checked ModuleIR, got keys: %v", want, refs)
			}
		}
		if refs["helper"].IsRecursive {
			t.Fatalf("local helper calling y.helper must not be marked self-recursive")
		}
		if _, leaked := refs["col/x::inner"]; leaked {
			t.Fatalf("unused private col/x::inner should not be embedded")
		}
	})

	// 9. Transitive 3-level body edit (top -> mid -> leaf):
	// editing leaf's body (3 -> 8) must refresh embedded copies all the way up to top.
	t.Run("transitive_body_edit_refreshes_3level_cache", func(t *testing.T) {
		t3Cache := NewDeclInterfaceCache()
		mkLeaf := func(raw, bodyVal string) *spec.File {
			return &spec.File{
				Module: "t3/leaf",
				Source: spec.NewSourceFile("t3/leaf.fari", []byte(raw)),
				Decls: []spec.Decl{
					&spec.RefrainDecl{
						Export: true,
						Name:   "leaf_fn",
						Ret:    namedT("Range", argN("0"), argN("10")),
						Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit(bodyVal, ""), Span: sp(1)}},
						Span:   sp(1),
					},
				},
			}
		}
		fileMid := &spec.File{
			Module: "t3/mid",
			Source: spec.NewSourceFile("t3/mid.fari", []byte("mid-v1")),
			Decls: []spec.Decl{
				&spec.ImportDecl{Path: "t3/leaf", Alias: "leaf", Span: sp(1)},
				&spec.RefrainDecl{
					Export: true,
					Name:   "mid_fn",
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body: []spec.Stmt{
						&spec.ReturnStmt{
							Value: &spec.CallExpr{Callee: &spec.FieldAccessExpr{Target: ident("leaf"), Field: "leaf_fn", Span: sp(2)}, Span: sp(2)},
							Span:  sp(2),
						},
					},
					Span: sp(2),
				},
			},
		}
		fileTop := &spec.File{
			Module: "t3/top",
			Source: spec.NewSourceFile("t3/top.fari", []byte("top-v1")),
			Decls: []spec.Decl{
				&spec.ImportDecl{Path: "t3/mid", Alias: "mid", Span: sp(1)},
				&spec.RefrainDecl{
					Export: true,
					Name:   "top_fn",
					Ret:    namedT("Range", argN("0"), argN("10")),
					Body: []spec.Stmt{
						&spec.ReturnStmt{
							Value: &spec.CallExpr{Callee: &spec.FieldAccessExpr{Target: ident("mid"), Field: "mid_fn", Span: sp(2)}, Span: sp(2)},
							Span:  sp(2),
						},
					},
					Span: sp(2),
				},
			},
		}
		t3Files := map[string]*spec.File{
			"t3/leaf": mkLeaf("leaf-v1", "3"),
			"t3/mid":  fileMid,
		}
		top1, diags := CheckWithImports(fileTop, deps, prof, MapModuleResolver(t3Files), t3Cache)
		if diags.HasErrors() {
			t.Fatalf("t3 initial check failed: %s", diags.Error())
		}
		if rdiags := Recheck(top1, deps, prof); rdiags.HasErrors() {
			t.Fatalf("t3 initial Recheck failed: %s", rdiags.Error())
		}
		if got := findRefrainReturnUint(t, top1, "t3/leaf::leaf_fn"); got != 3 {
			t.Fatalf("expected t3/leaf::leaf_fn body 3, got %d", got)
		}

		// Edit leaf_fn body 3 -> 8: both mid and top refresh-hit and top carries 8!
		t3Files["t3/leaf"] = mkLeaf("leaf-v2", "8")
		top2, diags := CheckWithImports(fileTop, deps, prof, MapModuleResolver(t3Files), t3Cache)
		if diags.HasErrors() {
			t.Fatalf("t3 body-edit check failed: %s", diags.Error())
		}
		if rdiags := Recheck(top2, deps, prof); rdiags.HasErrors() {
			t.Fatalf("t3 body-edit Recheck failed: %s", rdiags.Error())
		}
		if got := findRefrainReturnUint(t, top2, "t3/leaf::leaf_fn"); got != 8 {
			t.Fatalf("expected refreshed t3/leaf::leaf_fn body 8, got %d", got)
		}
		if got := findRefrainReturnUint(t, top1, "t3/leaf::leaf_fn"); got != 3 {
			t.Fatalf("top1 should remain immutable with 3, got %d", got)
		}
	})

	// 10. Source-less synthetic AST edits must invalidate cache (rawFileDigest fallback).
	t.Run("sourceless_ast_edit_invalidates_cache", func(t *testing.T) {
		slCache := NewDeclInterfaceCache()
		mkSynth := func(bodyVal string) *spec.File {
			return &spec.File{
				Module: "synth/mod",
				Decls: []spec.Decl{
					&spec.RefrainDecl{
						Export: true,
						Name:   "f",
						Ret:    namedT("Range", argN("0"), argN("10")),
						Body:   []spec.Stmt{&spec.ReturnStmt{Value: intLit(bodyVal, ""), Span: sp(1)}},
						Span:   sp(1),
					},
				},
			}
		}
		m1, diags := CheckWithImports(mkSynth("3"), deps, prof, nil, slCache)
		if diags.HasErrors() {
			t.Fatalf("synth v1 failed: %s", diags.Error())
		}
		m2, diags := CheckWithImports(mkSynth("7"), deps, prof, nil, slCache)
		if diags.HasErrors() {
			t.Fatalf("synth v2 failed: %s", diags.Error())
		}
		if m2 == m1 {
			t.Fatalf("editing Source-less synthetic AST must invalidate cache, not return stale m1")
		}
		if got := findRefrainReturnUint(t, m2, "f"); got != 7 {
			t.Fatalf("expected synth v2 body 7, got %d", got)
		}
	})
}

func TestRecordSpreadPreservesBase(t *testing.T) {
	prof := spec.DefaultProfile()
	baseRecTy := &spec.RecordTypeExpr{
		Fields: []spec.FieldAST{
			{Name: "a", Type: namedT("Range", argN("0"), argN("100"))},
			{Name: "b", Type: namedT("Bool")},
		},
		Span: sp(1),
	}

	// Closed structural record update preserves non-overridden field `b` in IRRecord (passes Recheck!).
	fUpdate := &spec.File{
		Module: "spread_update",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bump",
			Args: []spec.FieldAST{{Name: "r", Type: baseRecTy}},
			Ret:  baseRecTy,
			Body: []spec.Stmt{&spec.ReturnStmt{
				Value: &spec.RecordExpr{
					Fields: []spec.RecordFieldInit{{Name: "a", Value: intLit("42", ""), Span: sp(2)}},
					Spread: ident("r"),
					Span:   sp(2),
				},
				Span: sp(2),
			}},
			Span: sp(1),
		}},
	}
	mod := assertAdmit(t, fUpdate, prof)
	// Confirm elaborated IR binds spread base via IRLet and preserves field `b` via IRField.
	retIR, ok := mod.Refrains[0].Body.(*spec.IRReturn)
	if !ok {
		t.Fatalf("expected IRReturn, got %T", mod.Refrains[0].Body)
	}
	letIR, ok := retIR.Value.(*spec.IRLet)
	if !ok {
		t.Fatalf("expected spread IRLet preserving base, got %T", retIR.Value)
	}
	recIR, ok := letIR.Body.(*spec.IRRecord)
	if !ok || len(recIR.Fields) != 2 {
		t.Fatalf("expected IRRecord with 2 preserved fields, got %T (%+v)", letIR.Body, letIR.Body)
	}

	// Closed structural record extension preserves base fields + adds `c`.
	extRecTy := &spec.RecordTypeExpr{
		Fields: []spec.FieldAST{
			{Name: "a", Type: namedT("Range", argN("0"), argN("100"))},
			{Name: "b", Type: namedT("Bool")},
			{Name: "c", Type: namedT("Bool")},
		},
		Span: sp(1),
	}
	fExtend := &spec.File{
		Module: "spread_extend",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "ext",
			Args: []spec.FieldAST{{Name: "r", Type: baseRecTy}},
			Ret:  extRecTy,
			Body: []spec.Stmt{&spec.ReturnStmt{
				Value: &spec.RecordExpr{
					Fields: []spec.RecordFieldInit{{Name: "c", Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
					Spread: ident("r"),
					Span:   sp(2),
				},
				Span: sp(2),
			}},
			Span: sp(1),
		}},
	}
	assertAdmit(t, fExtend, prof)

	// Incompatible field override type rejects with F4-TYPE.
	fBadOverride := &spec.File{
		Module: "spread_bad_override",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad",
			Args: []spec.FieldAST{{Name: "r", Type: baseRecTy}},
			Ret:  baseRecTy,
			Body: []spec.Stmt{&spec.ReturnStmt{
				Value: &spec.RecordExpr{
					Fields: []spec.RecordFieldInit{{Name: "a", Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
					Spread: ident("r"),
					Span:   sp(2),
				},
				Span: sp(2),
			}},
			Span: sp(1),
		}},
	}
	assertReject(t, fBadOverride, prof, spec.ErrType)

	// Nominal record spread preserves base fields and passes Recheck.
	fNom := &spec.File{
		Module: "spread_nominal",
		Decls: []spec.Decl{
			&spec.RecordDecl{Name: "Pair", Fields: []spec.FieldAST{
				{Name: "x", Type: namedT("Range", argN("0"), argN("10"))},
				{Name: "y", Type: namedT("Bool")},
			}, Span: sp(1)},
			&spec.RefrainDecl{
				Name: "flip_y",
				Args: []spec.FieldAST{{Name: "p", Type: namedT("Pair")}},
				Ret:  namedT("Pair"),
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.RecordExpr{
						TypeName: "Pair",
						Fields:   []spec.RecordFieldInit{{Name: "y", Value: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
						Spread:   ident("p"),
						Span:     sp(2),
					},
					Span: sp(2),
				}},
				Span: sp(2),
			},
		},
	}
	assertAdmit(t, fNom, prof)

	// Overriding a linear field in record spread drops the base's linear field -> F4-USE.
	onceFnTy := &spec.FnTypeExpr{Once: true, Params: []spec.TypeExpr{namedT("Bool")}, Ret: namedT("Bool"), Span: sp(1)}
	onceLit := &spec.ClosureExpr{
		Once:   true,
		Params: []spec.FieldAST{{Name: "b", Type: namedT("Bool")}},
		Body:   ident("b"),
		Span:   sp(2),
	}
	fLinearOverride := &spec.File{
		Module: "spread_linear_override",
		Decls: []spec.Decl{
			&spec.RecordDecl{Name: "LinRec", Fields: []spec.FieldAST{
				{Name: "k", Type: onceFnTy},
				{Name: "flag", Type: namedT("Bool")},
			}, Span: sp(1)},
			&spec.RefrainDecl{
				Name: "replace_k",
				Args: []spec.FieldAST{{Name: "r", Type: namedT("LinRec")}},
				Ret:  namedT("LinRec"),
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.RecordExpr{
						TypeName: "LinRec",
						Fields:   []spec.RecordFieldInit{{Name: "k", Value: onceLit, Span: sp(2)}},
						Spread:   ident("r"),
						Span:     sp(2),
					},
					Span: sp(2),
				}},
				Span: sp(2),
			},
		},
	}
	assertReject(t, fLinearOverride, prof, spec.ErrUse)
}

func TestFinSubtypeQuantity(t *testing.T) {
	prof := spec.DefaultProfile()

	// Admit Fin<10> <= Range<0, 9> and Fin<10> <= UInt (passes both Check and Recheck).
	fConstOK := &spec.File{
		Module: "fin_const_ok",
		Decls: []spec.Decl{
			&spec.RefrainDecl{
				Name: "to_range",
				Args: []spec.FieldAST{{Name: "i", Type: namedT("Fin", argN("10"))}},
				Ret:  namedT("Range", argN("0"), argN("9")),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("i"), Span: sp(1)}},
				Span: sp(1),
			},
			&spec.RefrainDecl{
				Name: "to_uint",
				Args: []spec.FieldAST{{Name: "i", Type: namedT("Fin", argN("10"))}},
				Ret:  namedT("UInt"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("i"), Span: sp(2)}},
				Span: sp(2),
			},
		},
	}
	assertAdmit(t, fConstOK, prof)

	// Admit symbolic Fin<N> <= Range<0, N> where N <= 100.
	fSymOK := &spec.File{
		Module: "fin_sym_ok",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name:   "sym_range",
			Params: []spec.BinderAST{binder("N", "Nat")},
			Where:  []spec.PredicateAST{{Left: &spec.NatAST{Op: "var", Value: "N", Span: sp(1)}, Op: "<=", Right: &spec.NatAST{Op: "const", Value: "100", Span: sp(1)}, Span: sp(1)}},
			Args:   []spec.FieldAST{{Name: "i", Type: namedT("Fin", argNVar("N"))}},
			Ret:    namedT("Range", argN("0"), argNVar("N")),
			Body:   []spec.Stmt{&spec.ReturnStmt{Value: ident("i"), Span: sp(1)}},
			Span:   sp(1),
		}},
	}
	assertAdmit(t, fSymOK, prof)

	// Reject Fin<10> <= Range<1, 9> (L > 0) -> F4-BOUND.
	fBadLow := &spec.File{
		Module: "fin_bad_low",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_low",
			Args: []spec.FieldAST{{Name: "i", Type: namedT("Fin", argN("10"))}},
			Ret:  namedT("Range", argN("1"), argN("9")),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("i"), Span: sp(1)}},
			Span: sp(1),
		}},
	}
	assertReject(t, fBadLow, prof, spec.ErrBound)

	// Reject Fin<10> <= Range<0, 8> (N > H + 1) -> F4-BOUND.
	fBadHigh := &spec.File{
		Module: "fin_bad_high",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_high",
			Args: []spec.FieldAST{{Name: "i", Type: namedT("Fin", argN("10"))}},
			Ret:  namedT("Range", argN("0"), argN("8")),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("i"), Span: sp(1)}},
			Span: sp(1),
		}},
	}
	assertReject(t, fBadHigh, prof, spec.ErrBound)

	// Reject Fin<10> <= Quantity<ms, 0, 10> (dimension mismatch) -> F4-UNIT.
	fBadUnit := &spec.File{
		Module: "fin_bad_unit",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_unit",
			Args: []spec.FieldAST{{Name: "i", Type: namedT("Fin", argN("10"))}},
			Ret:  namedT("Quantity", argRaw("ms"), argN("0"), argN("10")),
			Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("i"), Span: sp(1)}},
			Span: sp(1),
		}},
	}
	assertReject(t, fBadUnit, prof, spec.ErrUnit)
}

func TestRulingAndRecourseChecks(t *testing.T) {
	prof := spec.DefaultProfile()

	rulingDecls := func(recourseType spec.TypeExpr) []spec.Decl {
		return []spec.Decl{
			&spec.ChoiceDecl{Name: "Step", Variants: []spec.VariantAST{
				{Name: "Retry", Span: sp(1)},
				{Name: "EscalateOps", Span: sp(1)},
			}, Span: sp(1)},
			&spec.ChoiceDecl{
				Name:   "Verdict",
				Params: []spec.BinderAST{binder("G", "Data"), binder("W", "Data"), binder("E", "Data")},
				Variants: []spec.VariantAST{
					{Name: "Grant", Payload: []spec.PayloadAST{{Type: namedT("G")}}, Span: sp(2)},
					{Name: "Deny", Span: sp(2)},
					{Name: "Defer", Payload: []spec.PayloadAST{{Type: namedT("W")}}, Span: sp(2)},
					{Name: "Escalate", Payload: []spec.PayloadAST{{Type: namedT("E")}}, Span: sp(2)},
				},
				Span: sp(2),
			},
			&spec.RecordDecl{
				Name:   "Ruling",
				Params: []spec.BinderAST{binder("G", "Data"), binder("W", "Data"), binder("E", "Data"), binder("Next", "Data"), binder("N", "Nat")},
				Fields: []spec.FieldAST{
					{Name: "verdict", Type: namedT("Verdict", argT(namedT("G")), argT(namedT("W")), argT(namedT("E")))},
					{Name: "reason", Type: namedT("Utf8", argN("1"), argN("64"))},
					{Name: "recourse", Type: recourseType},
				},
				Span: sp(3),
			},
		}
	}

	windowRulingRet := namedT("Ruling",
		argT(namedT("Range", argN("0"), argN("100"))),
		argT(namedT("Bool")),
		argT(namedT("Utf8", argN("1"), argN("32"))),
		argT(namedT("Step")),
		argN("2"),
	)

	// 1. Valid ruling with recourse note + grant / deny / defer / escalate admits & passes Recheck.
	fOK := &spec.File{
		Module: "ruling_ok",
		Decls: append(rulingDecls(namedT("Window", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			IsDecision: true,
			Name:       "judge",
			Args:       []spec.FieldAST{{Name: "ok", Type: namedT("Bool")}},
			Ret:        windowRulingRet,
			Body: []spec.Stmt{
				&spec.RecourseNoteStmt{Value: ident("Retry"), Span: sp(4)},
				&spec.IfStmt{
					Cond: ident("ok"),
					Then: []spec.Stmt{
						&spec.RulingStmt{Kind: "grant", Payload: intLit("80", ""), Reason: &spec.StringLitExpr{Value: "approved", Span: sp(5)}, Span: sp(5)},
					},
					Else: []spec.Stmt{
						&spec.RulingStmt{Kind: "deny", Reason: &spec.StringLitExpr{Value: "rejected", Span: sp(6)}, Span: sp(6)},
					},
					Span: sp(5),
				},
			},
			Span: sp(4),
		}),
	}
	assertAdmit(t, fOK, prof)

	// 2. Wrong payload type on `grant` -> F4-TYPE.
	fBadPayload := &spec.File{
		Module: "ruling_bad_payload",
		Decls: append(rulingDecls(namedT("Window", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			Name: "judge",
			Ret:  windowRulingRet,
			Body: []spec.Stmt{
				&spec.RulingStmt{Kind: "grant", Payload: &spec.BoolLitExpr{Value: true, Span: sp(4)}, Reason: &spec.StringLitExpr{Value: "bad", Span: sp(4)}, Span: sp(4)},
			},
			Span: sp(4),
		}),
	}
	assertReject(t, fBadPayload, prof, spec.ErrType)

	// 3. Payload on nullary `deny` -> F4-TYPE.
	fDenyPayload := &spec.File{
		Module: "ruling_deny_payload",
		Decls: append(rulingDecls(namedT("Window", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			Name: "judge",
			Ret:  windowRulingRet,
			Body: []spec.Stmt{
				&spec.RulingStmt{Kind: "deny", Payload: intLit("1", ""), Reason: &spec.StringLitExpr{Value: "bad", Span: sp(4)}, Span: sp(4)},
			},
			Span: sp(4),
		}),
	}
	assertReject(t, fDenyPayload, prof, spec.ErrType)

	// 4. Missing required `because` reason -> F4-TYPE.
	fMissingReason := &spec.File{
		Module: "ruling_missing_reason",
		Decls: append(rulingDecls(namedT("Window", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			Name: "judge",
			Ret:  windowRulingRet,
			Body: []spec.Stmt{
				&spec.RulingStmt{Kind: "deny", Span: sp(4)},
			},
			Span: sp(4),
		}),
	}
	assertReject(t, fMissingReason, prof, spec.ErrType)

	// 5. Wrong recourse element type -> F4-TYPE.
	fBadRecourseElem := &spec.File{
		Module: "ruling_bad_recourse_elem",
		Decls: append(rulingDecls(namedT("Window", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			Name: "judge",
			Ret:  windowRulingRet,
			Body: []spec.Stmt{
				&spec.RecourseNoteStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(4)}, Span: sp(4)},
				&spec.RulingStmt{Kind: "deny", Reason: &spec.StringLitExpr{Value: "no", Span: sp(5)}, Span: sp(5)},
			},
			Span: sp(4),
		}),
	}
	assertReject(t, fBadRecourseElem, prof, spec.ErrType)

	// 6. Recourse count below NonEmpty lower bound (0 < 1) -> F4-BOUND.
	fNonEmptyUnderflow := &spec.File{
		Module: "ruling_nonempty_underflow",
		Decls: append(rulingDecls(namedT("NonEmpty", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			Name: "judge",
			Ret:  windowRulingRet,
			Body: []spec.Stmt{
				&spec.RulingStmt{Kind: "deny", Reason: &spec.StringLitExpr{Value: "no", Span: sp(4)}, Span: sp(4)},
			},
			Span: sp(4),
		}),
	}
	assertReject(t, fNonEmptyUnderflow, prof, spec.ErrBound)

	// 7. Recourse count exceeding Window upper bound (3 > 2) -> F4-BOUND.
	fOverflow := &spec.File{
		Module: "ruling_recourse_overflow",
		Decls: append(rulingDecls(namedT("Window", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			Name: "judge",
			Ret:  windowRulingRet,
			Body: []spec.Stmt{
				&spec.RecourseNoteStmt{Value: ident("Retry"), Span: sp(4)},
				&spec.RecourseNoteStmt{Value: ident("Retry"), Span: sp(5)},
				&spec.RecourseNoteStmt{Value: ident("EscalateOps"), Span: sp(6)},
				&spec.RulingStmt{Kind: "deny", Reason: &spec.StringLitExpr{Value: "no", Span: sp(7)}, Span: sp(7)},
			},
			Span: sp(4),
		}),
	}
	assertReject(t, fOverflow, prof, spec.ErrBound)

	// 8. IFC leak: secret-conditioned ruling returning into Public Ruling -> F4-FLOW.
	fFlowLeak := &spec.File{
		Module: "ruling_flow_leak",
		Decls: append(rulingDecls(namedT("Window", argT(namedT("Next")), argNVar("N"))), &spec.RefrainDecl{
			Name: "judge",
			Args: []spec.FieldAST{{Name: "secret", Type: &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: spec.LabelAST{Readers: []string{"alice"}, Span: sp(4)}, Span: sp(4)}}},
			Ret:  windowRulingRet,
			Body: []spec.Stmt{
				&spec.IfStmt{
					Cond: ident("secret"),
					Then: []spec.Stmt{&spec.RulingStmt{Kind: "grant", Payload: intLit("1", ""), Reason: &spec.StringLitExpr{Value: "ok", Span: sp(5)}, Span: sp(5)}},
					Else: []spec.Stmt{&spec.RulingStmt{Kind: "deny", Reason: &spec.StringLitExpr{Value: "no", Span: sp(6)}, Span: sp(6)}},
					Span: sp(5),
				},
			},
			Span: sp(4),
		}),
	}
	assertReject(t, fFlowLeak, prof, spec.ErrFlow)
}

func TestPartitionCallbackAndLengthSum(t *testing.T) {
	prof := spec.DefaultProfile()
	elemTy := namedT("Range", argN("0"), argN("10"))
	goodPred := &spec.ClosureExpr{
		Params: []spec.FieldAST{{Name: "x", Type: elemTy}},
		Body:   &spec.BoolLitExpr{Value: true, Span: sp(2)},
		Span:   sp(2),
	}

	// 1. Existential length-sum witness `exists K: Nat where K <= N . (Vec<T, K>, Vec<T, N - K>)`
	// admitted and rechecked!
	kLeqN := spec.PredicateAST{
		Left:  &spec.NatAST{Op: "var", Value: "K", Span: sp(1)},
		Op:    "<=",
		Right: &spec.NatAST{Op: "var", Value: "N", Span: sp(1)},
		Span:  sp(1),
	}
	nMinusK := spec.StaticArgAST{
		Nat: &spec.NatAST{
			Op:    "-",
			Left:  &spec.NatAST{Op: "var", Value: "N", Span: sp(1)},
			Right: &spec.NatAST{Op: "var", Value: "K", Span: sp(1)},
			Span:  sp(1),
		},
		Span: sp(1),
	}
	existsPartRet := &spec.ExistsTypeExpr{
		Binder: binder("K", "Nat"),
		Where:  []spec.PredicateAST{kLeqN},
		Body: &spec.TupleTypeExpr{
			Elems: []spec.TypeExpr{
				namedT("Vec", argT(elemTy), argNVar("K")),
				namedT("Vec", argT(elemTy), nMinusK),
			},
			Span: sp(1),
		},
		Span: sp(1),
	}
	fExistsOK := &spec.File{
		Module: "part_exists_ok",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name:   "split_vec",
			Params: []spec.BinderAST{binder("N", "Nat")},
			Args:   []spec.FieldAST{{Name: "xs", Type: namedT("Vec", argT(elemTy), argNVar("N"))}},
			Ret:    existsPartRet,
			Body: []spec.Stmt{
				&spec.ReturnStmt{Value: call("partition", ident("xs"), goodPred), Span: sp(2)},
			},
			Span: sp(1),
		}},
	}
	assertAdmit(t, fExistsOK, prof)

	// 2. Tuple-typed partition returning (Window<T, 4>, Window<T, 4>) admits & passes Recheck.
	fTupleOK := &spec.File{
		Module: "part_tuple_ok",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "split_win",
			Args: []spec.FieldAST{{Name: "xs", Type: namedT("Vec", argT(elemTy), argN("4"))}},
			Ret: &spec.TupleTypeExpr{
				Elems: []spec.TypeExpr{
					namedT("Window", argT(elemTy), argN("4")),
					namedT("Window", argT(elemTy), argN("4")),
				},
				Span: sp(1),
			},
			Body: []spec.Stmt{
				&spec.ReturnStmt{Value: call("partition", ident("xs"), goodPred), Span: sp(2)},
			},
			Span: sp(1),
		}},
	}
	assertAdmit(t, fTupleOK, prof)

	// 3. Reject wrong length-sum witness `(Vec<T, K>, Vec<T, N>)` instead of `N - K` -> F4-BOUND.
	badSumRet := &spec.ExistsTypeExpr{
		Binder: binder("K", "Nat"),
		Where:  []spec.PredicateAST{kLeqN},
		Body: &spec.TupleTypeExpr{
			Elems: []spec.TypeExpr{
				namedT("Vec", argT(elemTy), argNVar("K")),
				namedT("Vec", argT(elemTy), argNVar("N")),
			},
			Span: sp(1),
		},
		Span: sp(1),
	}
	fBadSum := &spec.File{
		Module: "part_bad_sum",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name:   "bad_split",
			Params: []spec.BinderAST{binder("N", "Nat")},
			Args:   []spec.FieldAST{{Name: "xs", Type: namedT("Vec", argT(elemTy), argNVar("N"))}},
			Ret:    badSumRet,
			Body: []spec.Stmt{
				&spec.ReturnStmt{Value: call("partition", ident("xs"), goodPred), Span: sp(2)},
			},
			Span: sp(1),
		}},
	}
	assertReject(t, fBadSum, prof, spec.ErrBound)

	// 4. Reject Once predicate -> F4-USE.
	oncePred := &spec.ClosureExpr{
		Once:   true,
		Params: []spec.FieldAST{{Name: "x", Type: elemTy}},
		Body:   &spec.BoolLitExpr{Value: true, Span: sp(2)},
		Span:   sp(2),
	}
	fOnce := &spec.File{
		Module: "part_once",
		Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "bad_once",
			Args: []spec.FieldAST{{Name: "xs", Type: namedT("Vec", argT(elemTy), argN("4"))}},
			Ret:  namedT("Unit"),
			Body: []spec.Stmt{
				&spec.BindStmt{Pattern: &spec.WildPat{Span: sp(2)}, Value: call("partition", ident("xs"), oncePred), Span: sp(2)},
			},
			Span: sp(1),
		}},
	}
	assertReject(t, fOnce, prof, spec.ErrUse)

	// 5. Reject predicate with wrong arity (2 params), wrong param type (Bool), and non-Bool return (UInt) -> F4-TYPE.
	badPreds := []struct {
		name string
		pred *spec.ClosureExpr
	}{
		{
			name: "wrong_arity",
			pred: &spec.ClosureExpr{
				Params: []spec.FieldAST{{Name: "x", Type: elemTy}, {Name: "y", Type: elemTy}},
				Body:   &spec.BoolLitExpr{Value: true, Span: sp(2)},
				Span:   sp(2),
			},
		},
		{
			name: "wrong_param_type",
			pred: &spec.ClosureExpr{
				Params: []spec.FieldAST{{Name: "x", Type: namedT("Bool")}},
				Body:   &spec.BoolLitExpr{Value: true, Span: sp(2)},
				Span:   sp(2),
			},
		},
		{
			name: "non_bool_return",
			pred: &spec.ClosureExpr{
				Params: []spec.FieldAST{{Name: "x", Type: elemTy}},
				Body:   intLit("1", ""),
				Span:   sp(2),
			},
		},
	}
	for _, tc := range badPreds {
		t.Run(tc.name, func(t *testing.T) {
			f := &spec.File{
				Module: "part_" + tc.name,
				Decls: []spec.Decl{&spec.RefrainDecl{
					Name: "bad_cb",
					Args: []spec.FieldAST{{Name: "xs", Type: namedT("Vec", argT(elemTy), argN("4"))}},
					Ret:  namedT("Unit"),
					Body: []spec.Stmt{
						&spec.BindStmt{Pattern: &spec.WildPat{Span: sp(2)}, Value: call("partition", ident("xs"), tc.pred), Span: sp(2)},
					},
					Span: sp(1),
				}},
			}
			assertReject(t, f, prof, spec.ErrType)
		})
	}
}

func TestStaticEnvAndCheckCtxLazyClone(t *testing.T) {
	k := newStaticEnv(nil).clone()
	if k.binders != nil || k.skolems != nil || k.preds != nil || k.lacks != nil ||
		k.typeEqs != nil || k.natEqs != nil || k.skAliases != nil || k.scopes != nil {
		t.Fatalf("expected all empty staticEnv maps to remain nil after clone: %+v", k)
	}
	k.addBinder(spec.Binder{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}})
	k.addBinder(spec.Binder{Name: "T", Kind: spec.Kind{Tag: spec.KindData}})
	k.addLacks("R", "f")
	kc := k.clone()
	kc.addLacks("R", "g")
	if k.lacks["R"]["g"] {
		t.Fatalf("mutating cloned staticEnv.lacks leaked into original")
	}

	ctx := newCheckCtx(k, nil, spec.PureEffects(), "").clone()
	if ctx.gamma != nil || ctx.delta != nil || ctx.consumed != nil ||
		ctx.senderTail != nil || ctx.questionAns != nil || ctx.frameRefs != nil ||
		ctx.boundHere != nil || ctx.capturedSeen != nil || ctx.exits != nil {
		t.Fatalf("expected all empty checkCtx maps to remain nil after clone: %+v", ctx)
	}
	putMap(&ctx.gamma, "x", &varBinding{Name: "x"})
	putMap(&ctx.delta, "o1", spec.ResourceEntry{Origin: "o1"})
	putMap(&ctx.consumed, "o2", spec.ResourceEntry{Origin: "o2"})
	putMap(&ctx.senderTail, "s", "t1")
	putMap(&ctx.questionAns, "q", "a1")
	putMap(&ctx.frameRefs, "f1", &varBinding{Name: "r"})
	cc := ctx.clone()
	cc.gamma["x"].UseCount = 42
	if ctx.gamma["x"].UseCount != 0 {
		t.Fatalf("mutating cloned checkCtx.gamma entry leaked into original")
	}
}
