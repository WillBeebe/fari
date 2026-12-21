package cost

import (
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestT07_01_ResourceAlgebraAllocFree(t *testing.T) {
	an := NewAnalyzer()
	// T07-01: allocate 48, free 32, allocate 40, free 56 in KiB -> C=88, P=56, delta=0.
	s := an.Seq(Alloc("alloc_bytes", 48), Free("alloc_bytes", 32))
	s = an.Seq(s, Alloc("alloc_bytes", 40))
	s = an.Seq(s, Free("alloc_bytes", 56))

	if got := s.Cumulative["alloc_bytes"].Int64(); got != 88 {
		t.Fatalf("C = %d, want 88", got)
	}
	if got := s.Peak["alloc_bytes"].Int64(); got != 56 {
		t.Fatalf("P = %d, want 56", got)
	}
	if got := s.DeltaLow["alloc_bytes"].Int64(); got != 0 {
		t.Fatalf("DeltaLow = %d, want 0", got)
	}
	if got := s.DeltaHigh["alloc_bytes"].Int64(); got != 0 {
		t.Fatalf("DeltaHigh = %d, want 0", got)
	}

	// Profile restricting peak memory to 64 accepts; total allocation 64 rejects.
	peakProf := spec.DefaultProfile()
	peakProf.MaxPeakAllocBytes = 64
	if diag := an.CheckAdmission(s, peakProf, spec.Span{}); diag != nil {
		t.Fatalf("peak=64 profile unexpectedly rejected: %v", diag)
	}

	totalProf := spec.DefaultProfile()
	totalProf.MaxTotalAllocBytes = 64
	diag := an.CheckAdmission(s, totalProf, spec.Span{})
	if diag == nil || diag.Code != spec.ErrBudget {
		t.Fatalf("total=64 profile: got %v, want F4-BUDGET", diag)
	}
	if !strings.Contains(diag.Message, "alloc_bytes") {
		t.Fatalf("expected dominating dimension alloc_bytes in message: %s", diag.Message)
	}
}

func TestResourceAlgebraBranchParallelLoopAndDimensions(t *testing.T) {
	an := NewAnalyzer()

	// Distinct dimensions never cancel.
	a := an.Seq(Free("bytes", 100), Step("tickets", 5))
	if a.DeltaLow["bytes"].Int64() != -100 || a.Cumulative["tickets"].Int64() != 5 {
		t.Fatalf("distinct dimensions interfered: %+v", a)
	}

	// Branch interval hull.
	b := an.Branch(Alloc("bytes", 10), Free("bytes", 4))
	if b.Cumulative["bytes"].Int64() != 10 || b.Peak["bytes"].Int64() != 10 {
		t.Fatalf("branch C/P wrong: C=%v P=%v", b.Cumulative["bytes"], b.Peak["bytes"])
	}
	if b.DeltaLow["bytes"].Int64() != -4 || b.DeltaHigh["bytes"].Int64() != 10 {
		t.Fatalf("branch delta hull wrong: [%v, %v]", b.DeltaLow["bytes"], b.DeltaHigh["bytes"])
	}

	// Parallel adds C, P, Delta and takes max(D) + spawnJoinDepth.
	p := an.Parallel(Alloc("bytes", 20), Alloc("bytes", 30), 2)
	if p.Cumulative["bytes"].Int64() != 50 || p.Peak["bytes"].Int64() != 50 || p.Depth != 3 {
		t.Fatalf("parallel wrong: C=%v P=%v D=%d", p.Cumulative["bytes"], p.Peak["bytes"], p.Depth)
	}

	// Loop count == 0 is all zeros.
	z := an.Loop(Alloc("bytes", 16), 0)
	if len(z.Cumulative) != 0 || z.Depth != 0 {
		t.Fatalf("zero loop not zero: %+v", z)
	}

	// Leaky loop: 1 KiB leaked per iteration over 10 iterations -> C=10, Delta=10, P=10.
	leaky := an.Loop(Alloc("bytes", 1), 10)
	if leaky.Cumulative["bytes"].Int64() != 10 || leaky.DeltaHigh["bytes"].Int64() != 10 || leaky.Peak["bytes"].Int64() != 10 {
		t.Fatalf("leaky loop wrong: C=%v Delta=%v P=%v", leaky.Cumulative["bytes"], leaky.DeltaHigh["bytes"], leaky.Peak["bytes"])
	}

	// Zero-net loop body (alloc 4, free 4) over 10 iterations -> C=40, Delta=0, P=4.
	cleanBody := an.Seq(Alloc("bytes", 4), Free("bytes", 4))
	cleanLoop := an.Loop(cleanBody, 10)
	if cleanLoop.Cumulative["bytes"].Int64() != 40 || cleanLoop.DeltaHigh["bytes"].Int64() != 0 || cleanLoop.Peak["bytes"].Int64() != 4 {
		t.Fatalf("clean loop wrong: C=%v Delta=%v P=%v", cleanLoop.Cumulative["bytes"], cleanLoop.DeltaHigh["bytes"], cleanLoop.Peak["bytes"])
	}
}

func TestCostExprEvaluator(t *testing.T) {
	// (2 * x + max(3, y)) with x in [2, 4], y in [1, 5], cap = 100.
	expr := spec.CostExpr{
		Tag: spec.CostAdd,
		Children: []spec.CostExpr{
			{
				Tag: spec.CostMul,
				Children: []spec.CostExpr{
					{Tag: spec.CostConst, Const: big.NewInt(2)},
					{Tag: spec.CostVar, Var: "x"},
				},
			},
			{
				Tag: spec.CostMax,
				Children: []spec.CostExpr{
					{Tag: spec.CostConst, Const: big.NewInt(3)},
					{Tag: spec.CostVar, Var: "y"},
				},
			},
		},
	}
	env := map[string]Interval{
		"x": RangeInterval(2, 4),
		"y": RangeInterval(1, 5),
	}
	iv := EvalCostExpr(expr, env, 100)
	// Low: 2*2 + max(3,1) = 7; High: 2*4 + max(3,5) = 13.
	if iv.Low.Int64() != 7 || iv.High.Int64() != 13 {
		t.Fatalf("got [%v, %v], want [7, 13]", iv.Low, iv.High)
	}

	// Saturation at cap+1.
	ivSat := EvalCostExpr(expr, env, 10)
	if ivSat.Low.Int64() != 7 || ivSat.High.Int64() != 11 {
		t.Fatalf("saturated got [%v, %v], want [7, 11]", ivSat.Low, ivSat.High)
	}

	// Finite summation: sum_{i=0}^{3} (i + 1) = 1 + 2 + 3 + 4 = 10.
	lim := spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(4)}
	sumExpr := spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "i",
		Limit:    &lim,
		Children: []spec.CostExpr{
			{
				Tag: spec.CostAdd,
				Children: []spec.CostExpr{
					{Tag: spec.CostVar, Var: "i"},
					{Tag: spec.CostConst, Const: big.NewInt(1)},
				},
			},
		},
	}
	sumIv := EvalCostExpr(sumExpr, nil, 100)
	if sumIv.Low.Int64() != 10 || sumIv.High.Int64() != 10 {
		t.Fatalf("sum got [%v, %v], want [10, 10]", sumIv.Low, sumIv.High)
	}
}

func TestCostExprSumNoPrematureLimitSaturation(t *testing.T) {
	// (a) sum_{i=0}^{2-1} i = 0 + 1 = 1 > cap=0 -> [1, 1].
	lim2 := spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(2)}
	exprA := spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "i",
		Limit:    &lim2,
		Children: []spec.CostExpr{{Tag: spec.CostVar, Var: "i"}},
	}
	gotA := EvalCostExpr(exprA, nil, 0)
	if gotA.Low.Int64() != 1 || gotA.High.Int64() != 1 {
		t.Fatalf("case (a): got [%v, %v], want [1, 1]", gotA.Low, gotA.High)
	}

	// (b) sum_{i=0}^{4-1} (sum_{j=0}^{i-1} j) = 0 + 0 + 1 + 3 = 4 > cap=1 -> [2, 2].
	lim4 := spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(4)}
	limI := spec.CostExpr{Tag: spec.CostVar, Var: "i"}
	inner := spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "j",
		Limit:    &limI,
		Children: []spec.CostExpr{{Tag: spec.CostVar, Var: "j"}},
	}
	exprB := spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "i",
		Limit:    &lim4,
		Children: []spec.CostExpr{inner},
	}
	gotB := EvalCostExpr(exprB, nil, 1)
	if gotB.Low.Int64() != 2 || gotB.High.Int64() != 2 {
		t.Fatalf("case (b): got [%v, %v], want [2, 2]", gotB.Low, gotB.High)
	}

	// (c) sum_{i=0}^{N-1} i with unbound N and cap=0 -> [0, 1].
	limN := spec.CostExpr{Tag: spec.CostVar, Var: "N"}
	exprC := spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "i",
		Limit:    &limN,
		Children: []spec.CostExpr{{Tag: spec.CostVar, Var: "i"}},
	}
	gotC := EvalCostExpr(exprC, nil, 0)
	if gotC.Low.Int64() != 0 || gotC.High.Int64() != 1 {
		t.Fatalf("case (c): got [%v, %v], want [0, 1]", gotC.Low, gotC.High)
	}

	// Unbound N with identically zero body stays [0, 0] (0 * N == 0).
	exprZero := spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "i",
		Limit:    &limN,
		Children: []spec.CostExpr{{
			Tag: spec.CostMul,
			Children: []spec.CostExpr{
				{Tag: spec.CostConst, Const: big.NewInt(0)},
				{Tag: spec.CostVar, Var: "i"},
			},
		}},
	}
	gotZero := EvalCostExpr(exprZero, nil, 0)
	if gotZero.Low.Int64() != 0 || gotZero.High.Int64() != 0 {
		t.Fatalf("zero body sum: got [%v, %v], want [0, 0]", gotZero.Low, gotZero.High)
	}

	// Caller-provided variable larger than cap inside CostSum.Limit must not pre-saturate.
	gotEnv := EvalCostExpr(exprC, map[string]Interval{"N": PointInterval(2)}, 0)
	if gotEnv.Low.Int64() != 1 || gotEnv.High.Int64() != 1 {
		t.Fatalf("env N=2 cap=0: got [%v, %v], want [1, 1]", gotEnv.Low, gotEnv.High)
	}

	// Large limit > maxSumUnroll with growing body saturates both bounds to cap+1.
	gotLarge := EvalCostExpr(exprC, map[string]Interval{"N": PointInterval(100000)}, 5)
	if gotLarge.Low.Int64() != 6 || gotLarge.High.Int64() != 6 {
		t.Fatalf("large N=100000 cap=5: got [%v, %v], want [6, 6]", gotLarge.Low, gotLarge.High)
	}

	// Large limit > maxSumUnroll with constant body and cap=100000 yields exact [100000, 100000].
	exprConst := spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "i",
		Limit:    &limN,
		Children: []spec.CostExpr{{Tag: spec.CostConst, Const: big.NewInt(1)}},
	}
	gotLargeConst := EvalCostExpr(exprConst, map[string]Interval{"N": PointInterval(100000)}, 100000)
	if gotLargeConst.Low.Int64() != 100000 || gotLargeConst.High.Int64() != 100000 {
		t.Fatalf("large const sum: got [%v, %v], want [100000, 100000]", gotLargeConst.Low, gotLargeConst.High)
	}

	// Nested sum where the inner sum is in the outer limit and exceeds cap.
	gotNestedLim := EvalCostExpr(spec.CostExpr{
		Tag:      spec.CostSum,
		BoundVar: "k",
		Limit:    &exprB, // evaluates to 4
		Children: []spec.CostExpr{{Tag: spec.CostVar, Var: "k"}},
	}, nil, 0)
	if gotNestedLim.Low.Int64() != 1 || gotNestedLim.High.Int64() != 1 {
		t.Fatalf("nested limit sum: got [%v, %v], want [1, 1]", gotNestedLim.Low, gotNestedLim.High)
	}
}

func TestCheckAdmissionDominatingDimension(t *testing.T) {
	an := NewAnalyzer()
	prof := spec.CompactProfile() // MaxExpandedSteps=4096, MaxMountedOccurrences=80

	// steps=4097/4096 (~1.0002x) vs mounted=1024/80 (12.8x) -> mounted dominates.
	cs := spec.ZeroCost()
	cs.Cumulative["steps"] = big.NewInt(4097)
	cs.Cumulative["mounted"] = big.NewInt(1024)
	diag := an.CheckAdmission(cs, prof, spec.Span{})
	if diag == nil || diag.Code != spec.ErrBudget {
		t.Fatalf("got %v, want F4-BUDGET", diag)
	}
	if !strings.Contains(diag.Message, "mounted") {
		t.Fatalf("expected dominating dimension mounted, got: %s", diag.Message)
	}

	// Exact ratio tie (2x vs 2x): preserves deterministic slice order (steps before mounted).
	csTie := spec.ZeroCost()
	csTie.Cumulative["steps"] = big.NewInt(8192)
	csTie.Cumulative["mounted"] = big.NewInt(160)
	diagTie := an.CheckAdmission(csTie, prof, spec.Span{})
	if diagTie == nil || diagTie.Code != spec.ErrBudget {
		t.Fatalf("tie: got %v, want F4-BUDGET", diagTie)
	}
	if !strings.Contains(diagTie.Message, "steps") {
		t.Fatalf("tie: expected slice-order winner steps, got: %s", diagTie.Message)
	}
}

func TestT07_02_CheckMounted(t *testing.T) {
	an := NewAnalyzer()
	total, diag := an.CheckMounted(32, 32, spec.CompactProfile(), spec.Span{})
	if total != 1024 {
		t.Fatalf("total = %d, want 1024", total)
	}
	if diag == nil || diag.Code != spec.ErrBudget {
		t.Fatalf("got %v, want F4-BUDGET", diag)
	}
	if total2, diag2 := an.CheckMounted(2, 32, spec.CompactProfile(), spec.Span{}); diag2 != nil || total2 != 64 {
		t.Fatalf("expected 64 <= 80 to pass, got total=%d diag=%v", total2, diag2)
	}
}

func TestCheckCausalGraph_T07_03_to_T07_06(t *testing.T) {
	an := NewAnalyzer()

	// Valid DAG with external root -> ambient clock -> render.
	validNodes := []spec.ActivationNode{
		{ID: "input", ExternalRoot: true},
		{ID: "clock", AmbientClock: true},
		{ID: "render"},
	}
	validEdges := []spec.ActivationEdge{
		{From: "input", To: "clock", DecreasesRank: true, FanOut: 1},
		{From: "clock", To: "render", DecreasesRank: true, FanOut: 1},
	}
	if diag := an.CheckCausalGraph(validNodes, validEdges, spec.Span{}); diag != nil {
		t.Fatalf("valid DAG rejected: %v", diag)
	}

	// T07-03: eviction -> load -> insert -> eviction.
	t03Nodes := []spec.ActivationNode{
		{ID: "eviction"}, {ID: "load"}, {ID: "insert"},
	}
	t03Edges := []spec.ActivationEdge{
		{From: "eviction", To: "load"},
		{From: "load", To: "insert"},
		{From: "insert", To: "eviction"},
	}
	if diag := an.CheckCausalGraph(t03Nodes, t03Edges, spec.Span{}); diag == nil || diag.Code != spec.ErrCause || diag.Witness == "" {
		t.Fatalf("T07-03: got %v, want F4-CAUSE with cycle witness", diag)
	}

	// T07-04: child restarts exhausted parent clock (budget renewal).
	t04Nodes := []spec.ActivationNode{
		{ID: "parent", ExternalRoot: true},
		{ID: "child", RenewsBudget: true},
	}
	t04Edges := []spec.ActivationEdge{{From: "parent", To: "child"}}
	if diag := an.CheckCausalGraph(t04Nodes, t04Edges, spec.Span{}); diag == nil || diag.Code != spec.ErrCause {
		t.Fatalf("T07-04: got %v, want F4-CAUSE", diag)
	}

	// T07-05: measure -> child -> resize -> measure.
	t05Nodes := []spec.ActivationNode{
		{ID: "measure"}, {ID: "child"}, {ID: "resize"},
	}
	t05Edges := []spec.ActivationEdge{
		{From: "measure", To: "child"},
		{From: "child", To: "resize"},
		{From: "resize", To: "measure"},
	}
	if diag := an.CheckCausalGraph(t05Nodes, t05Edges, spec.Span{}); diag == nil || diag.Code != spec.ErrCause {
		t.Fatalf("T07-05: got %v, want F4-CAUSE", diag)
	}

	// T07-06: ambient clock without external root.
	t06Nodes := []spec.ActivationNode{
		{ID: "ambient", AmbientClock: true},
		{ID: "render"},
	}
	t06Edges := []spec.ActivationEdge{{From: "ambient", To: "render"}}
	if diag := an.CheckCausalGraph(t06Nodes, t06Edges, spec.Span{}); diag == nil || diag.Code != spec.ErrCause {
		t.Fatalf("T07-06: got %v, want F4-CAUSE", diag)
	}

	// External root with incoming internal producer.
	extNodes := []spec.ActivationNode{
		{ID: "internal"},
		{ID: "ext", ExternalRoot: true},
	}
	extEdges := []spec.ActivationEdge{{From: "internal", To: "ext"}}
	if diag := an.CheckCausalGraph(extNodes, extEdges, spec.Span{}); diag == nil || diag.Code != spec.ErrCause {
		t.Fatalf("external root with incoming producer: got %v, want F4-CAUSE", diag)
	}

	// Unknown effect and unbounded fan-out.
	if diag := an.CheckCausalGraph([]spec.ActivationNode{{ID: "u", UnknownEffect: true}}, nil, spec.Span{}); diag == nil || diag.Code != spec.ErrCause {
		t.Fatalf("unknown effect: got %v, want F4-CAUSE", diag)
	}
	if diag := an.CheckCausalGraph([]spec.ActivationNode{{ID: "f", UnboundedFan: true}}, nil, spec.Span{}); diag == nil || diag.Code != spec.ErrCause {
		t.Fatalf("unbounded fan-out: got %v, want F4-CAUSE", diag)
	}
}

func TestShareTableAndCrossAudienceFlow(t *testing.T) {
	st := NewShareTable()
	base := ShareKey{
		Op:         "classify",
		Params:     "v1",
		InputID:    "task-42",
		Revision:   7,
		Authority:  "owner-a",
		Label:      spec.SetLabel("alice"),
		Generation: 1,
	}

	// 40 materialized rows sharing 1 pure computation.
	for i := 0; i < 40; i++ {
		v, hit := st.GetOrCompute(base, func() any { return "actionable" })
		if v != "actionable" {
			t.Fatalf("unexpected value: %v", v)
		}
		if i == 0 && hit {
			t.Fatalf("first call should be a miss")
		}
		if i > 0 && !hit {
			t.Fatalf("subsequent call %d should be a hit", i)
		}
	}
	if st.Computations != 1 || st.Materializations != 40 {
		t.Fatalf("got computations=%d materializations=%d, want 1 and 40", st.Computations, st.Materializations)
	}

	// Cross-audience attach must be rejected with F4-FLOW.
	otherAudience := base
	otherAudience.Label = spec.SetLabel("bob")
	if _, _, diag := st.AttachOrReject(otherAudience, spec.Span{}); diag == nil || diag.Code != spec.ErrFlow {
		t.Fatalf("cross-audience reuse: got %v, want F4-FLOW", diag)
	}

	// LabelKind collision: SetLabel("alice") vs VarLabel("alice") must NOT collide and must reject with F4-FLOW.
	varAlice := base
	varAlice.Label = spec.VarLabel("alice")
	if _, hit, diag := st.AttachOrReject(varAlice, spec.Span{}); hit || diag == nil || diag.Code != spec.ErrFlow {
		t.Fatalf("SetLabel(alice) vs VarLabel(alice): got hit=%v diag=%v, want hit=false F4-FLOW", hit, diag)
	}

	// PublicLabel() vs VarLabel("Public") must NOT collide and must reject with F4-FLOW when VarLabel is cached.
	varPub := base
	varPub.InputID = "task-pub"
	varPub.Label = spec.VarLabel("Public")
	st.GetOrCompute(varPub, func() any { return "secret-var-pub" })
	realPub := varPub
	realPub.Label = spec.PublicLabel()
	if _, hit, diag := st.AttachOrReject(realPub, spec.Span{}); hit || diag == nil || diag.Code != spec.ErrFlow {
		t.Fatalf("VarLabel(Public) vs PublicLabel: got hit=%v diag=%v, want hit=false F4-FLOW", hit, diag)
	}

	// Formatting collision: SetLabel("a", "b") vs SetLabel("{a,b}") must NOT collide and must reject with F4-FLOW.
	braceKey := base
	braceKey.InputID = "task-brace"
	braceKey.Label = spec.SetLabel("{a,b}")
	st.GetOrCompute(braceKey, func() any { return "brace-secret" })
	pairKey := braceKey
	pairKey.Label = spec.SetLabel("a", "b")
	if _, hit, diag := st.AttachOrReject(pairKey, spec.Span{}); hit || diag == nil || diag.Code != spec.ErrFlow {
		t.Fatalf("SetLabel({a,b}) vs SetLabel(a,b): got hit=%v diag=%v, want hit=false F4-FLOW", hit, diag)
	}

	// Embedded NULs must NOT collide across fields.
	nul1 := ShareKey{Op: "a\x00b", Params: "c", InputID: "in", Revision: 1, Authority: "auth", Label: spec.PublicLabel(), Generation: 1}
	nul2 := ShareKey{Op: "a", Params: "b\x00c", InputID: "in", Revision: 1, Authority: "auth", Label: spec.PublicLabel(), Generation: 1}
	v1, hit1 := st.GetOrCompute(nul1, func() any { return "first" })
	v2, hit2 := st.GetOrCompute(nul2, func() any { return "second" })
	if hit1 || hit2 || v1 != "first" || v2 != "second" {
		t.Fatalf("embedded NUL collision: v1=%v hit1=%v v2=%v hit2=%v", v1, hit1, v2, hit2)
	}

	// Invalid UTF-8 bytes must encode injectively without panicking.
	rawKey := ShareKey{Op: "op\xff", Params: "\xfe", InputID: "in", Revision: 1, Authority: "auth", Label: spec.PublicLabel(), Generation: 1}
	hexLookalike := ShareKey{Op: "6f70ff", Params: "fe", InputID: "in", Revision: 1, Authority: "auth", Label: spec.PublicLabel(), Generation: 1}
	if _, hit := st.GetOrCompute(rawKey, func() any { return "raw" }); hit {
		t.Fatalf("expected rawKey miss")
	}
	if v, hit := st.GetOrCompute(hexLookalike, func() any { return "hex" }); hit || v != "hex" {
		t.Fatalf("invalid UTF-8 collided with hex lookalike: v=%v hit=%v", v, hit)
	}
}

func TestProjectionSurface_T07_07_to_T07_10_AndQuiescence(t *testing.T) {
	// T07-07: A -> B -> A before tick while A is displayed -> zero visual commits.
	surf := NewSurface("main", "A")
	surf.Stage(surf.Generation, "B", Rect{0, 0, 10, 10})
	surf.Stage(surf.Generation, "A", Rect{0, 0, 10, 10})
	if committed := surf.Tick(100); committed || surf.CommitCount != 0 {
		t.Fatalf("T07-07: expected 0 commits, got committed=%v count=%d", committed, surf.CommitCount)
	}

	// T07-08: Diamond badge + count driven by one shared classification -> 1 computation, 1 atomic commit.
	key := ShareKey{
		Op: "classify", Params: "default", InputID: "task-42",
		Revision: 2, Authority: "ui", Label: spec.PublicLabel(), Generation: surf.Generation,
	}
	badgeVal, _ := surf.Share.GetOrCompute(key, func() any { return "urgent" })
	countVal, _ := surf.Share.GetOrCompute(key, func() any { return "urgent" })
	surf.Stage(surf.Generation, badgeVal.(string)+":"+countVal.(string), Rect{0, 0, 100, 20})
	if committed := surf.Tick(200); !committed || surf.CommitCount != 1 || surf.Share.Computations != 1 {
		t.Fatalf("T07-08: committed=%v commits=%d computations=%d", committed, surf.CommitCount, surf.Share.Computations)
	}

	// T07-09: Detach while replacement and delayed reply are pending -> zero subsequent visual work.
	oldGen := surf.Generation
	surf.Stage(oldGen, "pending-replacement", Rect{0, 0, 50, 50})
	surf.EnqueueDelayedReply(oldGen, 500, "delayed-reply", Rect{0, 0, 50, 50})
	surf.Detach()
	if surf.ActiveHandles() != 0 {
		t.Fatalf("T07-09: expected 0 active handles after detach, got %d", surf.ActiveHandles())
	}
	if committed := surf.Tick(600); committed || surf.CommitCount != 1 {
		t.Fatalf("T07-09: unexpected visual work after detach: committed=%v commits=%d", committed, surf.CommitCount)
	}

	// T07-10: ComposePatch rejects non-adjacent patches with F4-SCOPE.
	p1 := Patch{Scope: "s1", From: 1, To: 2, Data: "a"}
	p2 := Patch{Scope: "s1", From: 3, To: 4, Data: "b"}
	if _, diag := ComposePatch(p1, p2, spec.Span{}); diag == nil || diag.Code != spec.ErrScope {
		t.Fatalf("T07-10: got %v, want F4-SCOPE", diag)
	}
	pAdj := Patch{Scope: "s1", From: 2, To: 3, Data: "b"}
	composed, diag := ComposePatch(p1, pAdj, spec.Span{})
	if diag != nil || composed.From != 1 || composed.To != 3 {
		t.Fatalf("adjacent patch compose failed: %+v, %v", composed, diag)
	}

	// Animation & quiescence simulation.
	if _, diag := NewAnimation("a0", 1000, 5, spec.CompactProfile(), spec.Span{}); diag == nil || diag.Code != spec.ErrBudget {
		t.Fatalf("compact profile should forbid animation, got %v", diag)
	}
	anim, diag := NewAnimation("a1", 1000, 3, spec.DefaultProfile(), spec.Span{})
	if diag != nil {
		t.Fatalf("reference profile should allow animation: %v", diag)
	}
	if diag := anim.RequestChildRestart("child-1", spec.Span{}); diag == nil || diag.Code != spec.ErrCause {
		t.Fatalf("child restart should return F4-CAUSE, got %v", diag)
	}

	// Advance deterministic clock beyond deadline + horizon; verify quiescence.
	liveSurf := NewSurface("quiesce", "init")
	liveSurf.EnqueueDelayedReply(liveSurf.Generation, 400, "updated", Rect{0, 0, 10, 10})
	for now := int64(0); now <= 2000; now += 250 {
		anim.Step(now)
		liveSurf.Tick(now)
	}
	if !anim.Stopped || anim.Samples != 3 {
		t.Fatalf("animation did not reach quiescence: stopped=%v samples=%d", anim.Stopped, anim.Samples)
	}
	if liveSurf.ActiveHandles() != 0 {
		t.Fatalf("surface still has active handles after horizon: %d", liveSurf.ActiveHandles())
	}
	commitsAtHorizon := liveSurf.CommitCount
	// Advance another full horizon: zero new visual work.
	for now := int64(2250); now <= 4000; now += 250 {
		if anim.Step(now) || liveSurf.Tick(now) {
			t.Fatalf("unexpected work after quiescence at t=%d", now)
		}
	}
	if liveSurf.CommitCount != commitsAtHorizon {
		t.Fatalf("commit count changed after quiescence: %d -> %d", commitsAtHorizon, liveSurf.CommitCount)
	}
}

func TestSurfaceTickOrderingHiddenAndDetachBoundary(t *testing.T) {
	// Out-of-order delayed replies commit in stable DeliverAt order.
	s := NewSurface("ordered", "init")
	g := s.Generation
	s.EnqueueDelayedReply(g, 200, "t200-first", Rect{0, 0, 1, 1})
	s.EnqueueDelayedReply(g, 100, "t100", Rect{1, 1, 1, 1})
	s.EnqueueDelayedReply(g, 200, "t200-second", Rect{2, 2, 1, 1})
	s.EnqueueDelayedReply(g, 500, "t500-future", Rect{3, 3, 1, 1})
	if !s.Tick(300) {
		t.Fatalf("expected commit at t=300")
	}
	if s.Displayed != "t200-second" || s.CommitCount != 1 {
		t.Fatalf("got displayed=%q commits=%d, want t200-second and 1", s.Displayed, s.CommitCount)
	}
	if len(s.DelayedReplies) != 1 || s.DelayedReplies[0].Value != "t500-future" {
		t.Fatalf("unexpected remaining delayed replies: %+v", s.DelayedReplies)
	}

	// Hidden surface coalesces due replies and retains DirtyMarker without committing until unhidden.
	h := NewSurface("hidden", "init")
	h.Hidden = true
	h.EnqueueDelayedReply(h.Generation, 200, "later")
	h.EnqueueDelayedReply(h.Generation, 100, "earlier")
	if committed := h.Tick(250); committed || h.CommitCount != 0 {
		t.Fatalf("hidden surface should not commit: committed=%v commits=%d", committed, h.CommitCount)
	}
	if !h.DirtyMarker || h.Pending == nil || h.Pending.Value != "later" {
		t.Fatalf("hidden surface state wrong: dirty=%v pending=%+v", h.DirtyMarker, h.Pending)
	}
	h.Hidden = false
	if committed := h.Tick(300); !committed || h.CommitCount != 1 || h.Displayed != "later" || h.DirtyMarker {
		t.Fatalf("unhidden commit wrong: committed=%v commits=%d displayed=%q dirty=%v", committed, h.CommitCount, h.Displayed, h.DirtyMarker)
	}

	// Detach before commit (while hidden & dirty) drops all pending state; detach after commit keeps committed value.
	hAbort := NewSurface("hidden-abort", "init")
	hAbort.Hidden = true
	hAbort.Stage(hAbort.Generation, "never-shown")
	hAbort.Tick(100)
	hAbort.Detach()
	hAbort.Hidden = false
	if hAbort.Tick(200) || hAbort.CommitCount != 0 || hAbort.Displayed != "init" || hAbort.DirtyMarker || hAbort.ActiveHandles() != 0 {
		t.Fatalf("detach before commit leaked state: %+v", hAbort)
	}

	h.Detach()
	if h.Stage(h.Generation, "after-detach") || h.Tick(400) || h.Displayed != "later" || h.CommitCount != 1 {
		t.Fatalf("detach after commit altered committed state: %+v", h)
	}
}

func TestCheckWindowedSearch(t *testing.T) {
	an := NewAnalyzer()
	// Valid: window=64, overlap=15, stride=49, maxPhrase=16.
	if diag := an.CheckWindowedSearch(64, 15, 49, 16, spec.Span{}); diag != nil {
		t.Fatalf("valid windowed search rejected: %v", diag)
	}
	// Invalid: stride == 0.
	if diag := an.CheckWindowedSearch(64, 15, 0, 16, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("stride=0: got %v, want F4-BOUND", diag)
	}
	// Invalid: window < maxPhrase.
	if diag := an.CheckWindowedSearch(8, 7, 1, 16, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("window<maxPhrase: got %v, want F4-BOUND", diag)
	}
	// Invalid: overlap < maxPhrase - 1.
	if diag := an.CheckWindowedSearch(64, 14, 50, 16, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("overlap<maxPhrase-1: got %v, want F4-BOUND", diag)
	}
	// Invalid: stride > window - overlap (insufficient actual overlap or uncovered gap).
	if diag := an.CheckWindowedSearch(64, 15, 60, 16, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("stride=60>window-overlap: got %v, want F4-BOUND", diag)
	}
	if diag := an.CheckWindowedSearch(64, 15, 1000, 16, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("stride=1000>window-overlap: got %v, want F4-BOUND", diag)
	}
	// Invalid: overlap >= window (including overlap == window and window == 0).
	if diag := an.CheckWindowedSearch(64, 64, 1, 16, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("overlap==window: got %v, want F4-BOUND", diag)
	}
	if diag := an.CheckWindowedSearch(64, 65, 1, 16, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("overlap>window: got %v, want F4-BOUND", diag)
	}
	if diag := an.CheckWindowedSearch(0, 0, 1, 0, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("window==0: got %v, want F4-BOUND", diag)
	}
	// Overflow-free boundary check at math.MaxUint64.
	if diag := an.CheckWindowedSearch(math.MaxUint64, math.MaxUint64-1, 1, math.MaxUint64, spec.Span{}); diag != nil {
		t.Fatalf("MaxUint64 valid window rejected: %v", diag)
	}
	if diag := an.CheckWindowedSearch(math.MaxUint64, math.MaxUint64-1, 2, math.MaxUint64, spec.Span{}); diag == nil || diag.Code != spec.ErrBound {
		t.Fatalf("MaxUint64 stride=2: got %v, want F4-BOUND", diag)
	}
}

func TestPhase3a4FaulhaberDepthAndRectCoalescing(t *testing.T) {
	t.Run("faulhaber_closed_form_polynomial_and_nested_sums", func(t *testing.T) {
		// sum_{i=0}^{999999} i^2 = 999999 * 1000000 * 1999999 / 6 = 333332833333500000.
		lim1M := spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(1_000_000)}
		sumSq := spec.CostExpr{
			Tag:      spec.CostSum,
			BoundVar: "i",
			Limit:    &lim1M,
			Children: []spec.CostExpr{{
				Tag: spec.CostMul,
				Children: []spec.CostExpr{
					{Tag: spec.CostVar, Var: "i"},
					{Tag: spec.CostVar, Var: "i"},
				},
			}},
		}
		gotSq := EvalCostExpr(sumSq, nil, 400_000_000_000_000_000)
		wantSq := int64(333332833333500000)
		if gotSq.Low.Int64() != wantSq || gotSq.High.Int64() != wantSq {
			t.Fatalf("sum i^2: got [%v, %v], want [%d, %d]", gotSq.Low, gotSq.High, wantSq, wantSq)
		}

		// sum_{i=0}^{999} i^3 = (999 * 1000 / 2)^2 = 249500250000.
		lim1k := spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(1000)}
		sumCube := spec.CostExpr{
			Tag:      spec.CostSum,
			BoundVar: "i",
			Limit:    &lim1k,
			Children: []spec.CostExpr{{
				Tag: spec.CostMul,
				Children: []spec.CostExpr{
					{Tag: spec.CostVar, Var: "i"},
					{Tag: spec.CostVar, Var: "i"},
					{Tag: spec.CostVar, Var: "i"},
				},
			}},
		}
		gotCube := EvalCostExpr(sumCube, nil, 1_000_000_000_000)
		wantCube := int64(249500250000)
		if gotCube.Low.Int64() != wantCube || gotCube.High.Int64() != wantCube {
			t.Fatalf("sum i^3: got [%v, %v], want [%d, %d]", gotCube.Low, gotCube.High, wantCube, wantCube)
		}

		// Nested polynomial sum: sum_{i=0}^{999} sum_{j=0}^{i-1} j = C(1000, 3) = 166167000.
		limI := spec.CostExpr{Tag: spec.CostVar, Var: "i"}
		nestedPoly := spec.CostExpr{
			Tag:      spec.CostSum,
			BoundVar: "i",
			Limit:    &lim1k,
			Children: []spec.CostExpr{{
				Tag:      spec.CostSum,
				BoundVar: "j",
				Limit:    &limI,
				Children: []spec.CostExpr{{Tag: spec.CostVar, Var: "j"}},
			}},
		}
		gotNested := EvalCostExpr(nestedPoly, nil, 200_000_000)
		wantNested := int64(166167000)
		if gotNested.Low.Int64() != wantNested || gotNested.High.Int64() != wantNested {
			t.Fatalf("nested sum: got [%v, %v], want [%d, %d]", gotNested.Low, gotNested.High, wantNested, wantNested)
		}

		// Non-polynomial index-dependent CostMax sum respects shared step budget and returns sound saturated bound.
		limBig := spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(100000)}
		nonPoly := spec.CostExpr{
			Tag:      spec.CostSum,
			BoundVar: "i",
			Limit:    &limBig,
			Children: []spec.CostExpr{{
				Tag: spec.CostMax,
				Children: []spec.CostExpr{
					{Tag: spec.CostVar, Var: "i"},
					{Tag: spec.CostConst, Const: big.NewInt(10)},
				},
			}},
		}
		gotNonPoly := EvalCostExpr(nonPoly, nil, 1_000_000_000)
		if gotNonPoly.High.Int64() != 1_000_000_001 {
			t.Fatalf("non-poly budgeted sum high: got %v, want cap+1 (1000000001)", gotNonPoly.High)
		}
	})

	t.Run("check_admission_enforces_cs_depth", func(t *testing.T) {
		an := NewAnalyzer()
		prof := spec.CompactProfile() // MaxExpandedSteps = 4096
		cs := spec.ZeroCost()
		cs.Depth = prof.MaxExpandedSteps + 1
		diag := an.CheckAdmission(cs, prof, spec.Span{})
		if diag == nil || diag.Code != spec.ErrBudget {
			t.Fatalf("expected F4-BUDGET for cs.Depth > MaxExpandedSteps, got %v", diag)
		}
		if !strings.Contains(diag.Message, "depth") {
			t.Fatalf("expected depth dimension in message, got %q", diag.Message)
		}
		cs.Depth = prof.MaxExpandedSteps
		if diag := an.CheckAdmission(cs, prof, spec.Span{}); diag != nil {
			t.Fatalf("expected cs.Depth == MaxExpandedSteps to pass, got %v", diag)
		}
	})

	t.Run("surface_stage_coalesces_damage_rects", func(t *testing.T) {
		s := NewSurface("dmg", "v0")
		g := s.Generation
		// Two disjoint rects plus one overlapping and one edge-adjacent rect before Tick.
		s.Stage(g, "v1", Rect{0, 0, 10, 10})
		s.Stage(g, "v2", Rect{5, 0, 10, 10})   // overlaps -> [0,0,15,10]
		s.Stage(g, "v3", Rect{15, 0, 5, 10})   // horizontally adjacent -> [0,0,20,10]
		s.Stage(g, "v4", Rect{100, 100, 8, 8}) // disjoint -> preserved alongside [0,0,20,10]
		if s.Pending == nil || len(s.Pending.Damage) != 2 {
			t.Fatalf("expected 2 coalesced pending rects, got %+v", s.Pending)
		}
		if !s.Tick(100) || s.Displayed != "v4" || len(s.Damage) != 2 {
			t.Fatalf("expected commit with 2 coalesced rects, got displayed=%q damage=%+v", s.Displayed, s.Damage)
		}
		wantA := Rect{0, 0, 20, 10}
		wantB := Rect{100, 100, 8, 8}
		hasA, hasB := false, false
		for _, r := range s.Damage {
			if r == wantA {
				hasA = true
			}
			if r == wantB {
				hasB = true
			}
		}
		if !hasA || !hasB {
			t.Fatalf("missing expected coalesced rects %+v and %+v in %+v", wantA, wantB, s.Damage)
		}
	})
}
