package uses

import (
	"math"
	"math/big"
	"reflect"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func testSpan(line int) spec.Span {
	return spec.Span{
		File:  "test.f4",
		Start: spec.Pos{Offset: line * 10, Line: line, Col: 1},
		End:   spec.Pos{Offset: line*10 + 5, Line: line, Col: 6},
	}
}

func TestJoinExitsAndExitMaps(t *testing.T) {
	c := NewChecker()
	sp := testSpan(10)

	alice := spec.SetLabel("Alice", "Bob")
	bob := spec.SetLabel("Bob", "Carol")

	a := spec.NewExitState(alice)
	a.Cost = spec.ZeroCost()
	a.ResultLabel = alice
	a.Facts = []spec.Constraint{spec.CLeq(spec.NatVar("n"), spec.NatConst(10)), spec.CEq(spec.NatVar("x"), spec.NatConst(1))}
	a.Cost.Cumulative["steps"] = big.NewInt(5)
	a.Cost.Peak["bytes"] = big.NewInt(40)
	a.Cost.DeltaLow["bytes"] = big.NewInt(-10)
	a.Cost.DeltaHigh["bytes"] = big.NewInt(10)
	a.Cost.Depth = 2
	a.Live["lin1"] = spec.ResourceEntry{Origin: "lin1", Discipline: spec.UseLinear, State: "open", Span: testSpan(1)}
	a.Live["aff1"] = spec.ResourceEntry{Origin: "aff1", Discipline: spec.UseAffine, State: "ready", Span: testSpan(2)}
	a.Live["aff_only_a"] = spec.ResourceEntry{Origin: "aff_only_a", Discipline: spec.UseAffine, State: "ready", Span: testSpan(3)}

	b := spec.NewExitState(bob)
	b.Cost = spec.ZeroCost()
	b.ResultLabel = bob
	b.Facts = []spec.Constraint{spec.CLeq(spec.NatVar("n"), spec.NatConst(10)), spec.CEq(spec.NatVar("y"), spec.NatConst(2))}
	b.Cost.Cumulative["steps"] = big.NewInt(9)
	b.Cost.Peak["bytes"] = big.NewInt(25)
	b.Cost.DeltaLow["bytes"] = big.NewInt(5)
	b.Cost.DeltaHigh["bytes"] = big.NewInt(20)
	b.Cost.Depth = 4
	b.Live["lin1"] = spec.ResourceEntry{Origin: "lin1", Discipline: spec.UseLinear, State: "open", Span: testSpan(4)}
	b.Live["aff1"] = spec.ResourceEntry{Origin: "aff1", Discipline: spec.UseAffine, State: "ready", Span: testSpan(5)}

	joined, diag := c.JoinExits(a, b, sp)
	if diag != nil {
		t.Fatalf("unexpected JoinExits error: %v", diag)
	}
	if !joined.PC.Equal(spec.SetLabel("Bob")) {
		t.Fatalf("expected PC=Bob, got %s", joined.PC)
	}
	if !joined.ResultLabel.Equal(spec.SetLabel("Bob")) {
		t.Fatalf("expected ResultLabel=Bob, got %s", joined.ResultLabel)
	}
	if len(joined.Facts) != 1 || joined.Facts[0].String() != "n <= 10" {
		t.Fatalf("expected common fact n <= 10, got %v", joined.Facts)
	}
	if !reflect.DeepEqual(joined.Dropped, []spec.OriginID{"aff_only_a"}) {
		t.Fatalf("expected Dropped=[aff_only_a], got %v", joined.Dropped)
	}
	if _, ok := joined.Live["lin1"]; !ok {
		t.Fatalf("expected lin1 to remain live")
	}
	if _, ok := joined.Live["aff1"]; !ok {
		t.Fatalf("expected aff1 to remain live")
	}
	if joined.Cost.Cumulative["steps"].Int64() != 9 || joined.Cost.Peak["bytes"].Int64() != 40 || joined.Cost.Depth != 4 {
		t.Fatalf("unexpected cost merge: %+v", joined.Cost)
	}
	if joined.Cost.DeltaLow["bytes"].Int64() != -10 || joined.Cost.DeltaHigh["bytes"].Int64() != 20 {
		t.Fatalf("expected delta hull [-10, 20], got [%v, %v]", joined.Cost.DeltaLow["bytes"], joined.Cost.DeltaHigh["bytes"])
	}

	// Linear mismatch across branches -> F4-USE.
	bMismatch := b.Clone()
	delete(bMismatch.Live, "lin1")
	if _, d := c.JoinExits(a, bMismatch, sp); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on linear mismatch, got %v", d)
	}

	// Linear incompatible states -> F4-USE.
	bState := b.Clone()
	e := bState.Live["lin1"]
	e.State = "closed"
	bState.Live["lin1"] = e
	if _, d := c.JoinExits(a, bState, sp); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on linear state mismatch, got %v", d)
	}

	// JoinExitMaps merges by ExitKind.
	xmA := spec.ExitMap{spec.NormalExit(): a, spec.FailExit("E1"): a}
	xmB := spec.ExitMap{spec.NormalExit(): b, spec.ReturnExit(): b}
	merged, diags := c.JoinExitMaps(xmA, xmB, sp)
	if len(diags) != 0 {
		t.Fatalf("unexpected JoinExitMaps diags: %v", diags)
	}
	if len(merged) != 3 {
		t.Fatalf("expected 3 exit kinds, got %d", len(merged))
	}
}

func TestContextBindAliasUseInspectDischarged(t *testing.T) {
	c := NewChecker()
	ctx := NewContext(spec.PublicLabel())

	// Reusable goes to Gamma.
	if orig := ctx.Bind("x", &spec.TPrim{Kind: spec.PrimBool}, "", "", testSpan(1)); orig != "" {
		t.Fatalf("expected reusable binding to return empty origin, got %q", orig)
	}
	if _, d := ctx.Use("x", testSpan(2), false); d != nil {
		t.Fatalf("unexpected error copying reusable: %v", d)
	}

	// Linear goes to Delta under stable OriginID.
	ticket := &spec.TTicket{Mesh: "M#1", ID: "t1"}
	orig := ctx.Bind("t", ticket, "M#1", "pending", testSpan(3))
	if orig == "" {
		t.Fatalf("expected non-empty origin for linear ticket")
	}
	// Copy on linear fails F4-USE.
	if _, d := ctx.Use("t", testSpan(4), false); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE copying linear resource, got %v", d)
	}
	// Inspect returns copyable projection without consuming.
	proj, d := ctx.Inspect("t", &spec.TPrim{Kind: spec.PrimBool}, testSpan(5))
	if d != nil || proj == nil {
		t.Fatalf("unexpected inspect error: %v", d)
	}
	// Alias + double-use detection with ConsumedAt.
	ctx.Alias("t_alias", "t")
	if _, d := ctx.Use("t", testSpan(6), true); d != nil {
		t.Fatalf("unexpected first move error: %v", d)
	}
	if _, d := ctx.Use("t_alias", testSpan(7), true); d == nil || d.Code != spec.ErrUse || len(d.Related) == 0 {
		t.Fatalf("expected F4-USE with ConsumedAt related span on alias double-use, got %v", d)
	}

	// CheckDischarged: affine dropped, live linear rejected.
	ctx2 := NewContext(spec.PublicLabel())
	affOrig := ctx2.Bind("p", &spec.TPermit{Kind: "SendPermit", Scope: "S#1"}, "S#1", "ready", testSpan(8))
	linOrig := ctx2.Bind("w", &spec.TWriter{Scope: "S#1"}, "S#1", "open", testSpan(9))
	dropped, diags := c.CheckDischarged(ctx2.Delta, nil, testSpan(10))
	if !reflect.DeepEqual(dropped, []spec.OriginID{affOrig}) {
		t.Fatalf("expected affine %q dropped, got %v", affOrig, dropped)
	}
	if len(diags) != 1 || diags[0].Code != spec.ErrUse || diags[0].Origin != string(linOrig) {
		t.Fatalf("expected F4-USE for live linear %q, got %v", linOrig, diags)
	}
}

func TestCallStageLeftToRightCleanup(t *testing.T) {
	// T04-03: earlier moved linear temp uncleaned on later argument failure -> F4-USE.
	ctx := NewContext(spec.PublicLabel())
	ctx.Bind("t", &spec.TTicket{Mesh: "M#1", ID: "t1"}, "M#1", "pending", testSpan(1))
	stage := NewCallStage(ctx, testSpan(2))
	if d := stage.EvalArg("t", testSpan(2), true); d != nil {
		t.Fatalf("unexpected EvalArg error: %v", d)
	}
	if d := stage.FailArg("BAD_ARG", nil, true, testSpan(3)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("T04-03: expected F4-USE on leaked linear arg, got %v", d)
	}

	// T04-04: discarding linear error payload on try -> F4-USE.
	ctx2 := NewContext(spec.PublicLabel())
	stage2 := NewCallStage(ctx2, testSpan(4))
	if d := stage2.FailArg("ERR_LIN", &spec.TWriter{Scope: "S#1"}, false, testSpan(5)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("T04-04: expected F4-USE on discarded linear error payload, got %v", d)
	}
	// Handled linear error payload succeeds.
	if d := stage2.FailArg("ERR_LIN", &spec.TWriter{Scope: "S#1"}, true, testSpan(5)); d != nil {
		t.Fatalf("expected handled linear error payload to succeed, got %v", d)
	}
}

func TestUsingScopeReverseDrain(t *testing.T) {
	ctx := NewContext(spec.PublicLabel())
	o1 := ctx.Bind("w1", &spec.TWriter{Scope: "S#1"}, "S#1", "open", testSpan(1))
	o2 := ctx.Bind("w2", &spec.TWriter{Scope: "S#1"}, "S#1", "open", testSpan(2))
	o3 := ctx.Bind("w3", &spec.TWriter{Scope: "S#1"}, "S#1", "open", testSpan(3))

	u := NewUsingScope(ctx)
	var order []spec.OriginID
	for _, o := range []spec.OriginID{o1, o2, o3} {
		if _, d := u.Register(o, func(id spec.OriginID) { order = append(order, id) }, testSpan(4)); d != nil {
			t.Fatalf("unexpected Register error: %v", d)
		}
	}
	// Explicitly complete o2.
	if d := u.Complete(o2, testSpan(5)); d != nil {
		t.Fatalf("unexpected Complete error: %v", d)
	}
	// Drain closes remaining slots in reverse order: o3, then o1.
	drained := u.Drain(testSpan(6))
	want := []spec.OriginID{o3, o1}
	if !reflect.DeepEqual(drained, want) || !reflect.DeepEqual(order, want) {
		t.Fatalf("expected reverse drain %v, got drained=%v order=%v", want, drained, order)
	}
	// Second drain is a no-op (exactly once).
	if again := u.Drain(testSpan(7)); len(again) != 0 {
		t.Fatalf("expected second drain to be empty, got %v", again)
	}
}

func TestScopeEscape(t *testing.T) {
	c := NewChecker()
	var gen ScopeGen
	s1 := gen.Fresh("S")
	s2 := gen.Fresh("S")
	if s1 == s2 {
		t.Fatalf("expected distinct generative scopes")
	}

	// Direct escape.
	if d := c.CheckScopeEscape(s1, &spec.TWriter{Scope: s1}, spec.PureEffects(), testSpan(1)); d == nil || d.Code != spec.ErrScope {
		t.Fatalf("expected F4-SCOPE on direct escape, got %v", d)
	}
	// Nested closure escape.
	fnType := &spec.TFn{
		Params:  []spec.Type{&spec.TPrim{Kind: spec.PrimUnit}},
		Ret:     &spec.TOption{Elem: &spec.THead{Scope: s1}},
		Effects: spec.PureEffects(),
	}
	if d := c.CheckScopeEscape(s1, fnType, spec.PureEffects(), testSpan(2)); d == nil || d.Code != spec.ErrScope {
		t.Fatalf("expected F4-SCOPE on nested closure escape, got %v", d)
	}
	// Effect row escape.
	eff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffCommit, Index: string(s1)}}, "")
	if d := c.CheckScopeEscape(s1, &spec.TPrim{Kind: spec.PrimUnit}, eff, testSpan(3)); d == nil || d.Code != spec.ErrScope {
		t.Fatalf("expected F4-SCOPE on effect row escape, got %v", d)
	}
	// Unrelated scope passes.
	if d := c.CheckScopeEscape(s1, &spec.TWriter{Scope: s2}, spec.PureEffects(), testSpan(4)); d != nil {
		t.Fatalf("expected unrelated scope to pass, got %v", d)
	}
}

func TestRetryAndSubmitAwait(t *testing.T) {
	c := NewChecker()
	ctx := NewContext(spec.PublicLabel())
	permitOrig := ctx.Bind("send_p", &spec.TPermit{Kind: "SendPermit", Scope: "M#1"}, "M#1", "ready", testSpan(1))

	// Refused restores permit.
	res, d := c.ApplySubmit(ctx, "send_p", SubmitRefused, nil, testSpan(2))
	if d != nil || !res.PermitRestored {
		t.Fatalf("expected SubmitRefused to restore permit, got res=%+v diag=%v", res, d)
	}

	// Accepted consumes permit and produces linear ticket; await consumes ticket.
	resAcc, d := c.ApplySubmit(ctx, "send_p", SubmitAccepted, &spec.TTicket{Mesh: "M#1", ID: "t1"}, testSpan(3))
	if d != nil || resAcc.TicketOrigin == "" {
		t.Fatalf("expected SubmitAccepted to produce ticket, got res=%+v diag=%v", resAcc, d)
	}
	if d := c.ApplyAwait(ctx, resAcc.TicketOrigin, AwaitTimedOut, testSpan(4)); d != nil {
		t.Fatalf("expected ApplyAwait to consume ticket, got %v", d)
	}
	// Double await fails.
	if d := c.ApplyAwait(ctx, resAcc.TicketOrigin, AwaitReplied, testSpan(5)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on double await, got %v", d)
	}

	// T04-12: Unknown delivery retires permit; retrying without fresh allowances fails F4-RETRY.
	ctx2 := NewContext(spec.PublicLabel())
	ctx2.Bind("send_p2", &spec.TPermit{Kind: "SendPermit", Scope: "M#1"}, "M#1", "ready", testSpan(6))
	resUnk, d := c.ApplySubmit(ctx2, "send_p2", SubmitUnknown, nil, testSpan(7))
	if d != nil || !resUnk.UncertainDelivery {
		t.Fatalf("expected SubmitUnknown to mark UncertainDelivery, got res=%+v diag=%v", resUnk, d)
	}
	if d := c.CheckRetry(RetrySpec{
		MaxRetries:        2,
		EntryResources:    []spec.OriginID{permitOrig},
		UncertainDelivery: true,
		AttemptAllowances: 1,
	}, testSpan(8)); d == nil || d.Code != spec.ErrRetry {
		t.Fatalf("T04-12: expected F4-RETRY on uncertain delivery retry, got %v", d)
	}
	// Fresh allowances >= N+1 succeed.
	if d := c.CheckRetry(RetrySpec{
		MaxRetries:        2,
		EntryResources:    []spec.OriginID{permitOrig},
		UncertainDelivery: true,
		AttemptAllowances: 3,
	}, testSpan(9)); d != nil {
		t.Fatalf("expected retry with N+1 fresh allowances to pass, got %v", d)
	}
}

func TestEffectsAuthorityIFCCredentialsClosureAndPatch(t *testing.T) {
	c := NewChecker()

	// Effects (F4-EFFECT).
	declared := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffRead, Index: "S1"}}, "")
	if d := c.CheckEffect(spec.Effect{Kind: spec.EffCommit, Index: "S1"}, declared, testSpan(1)); d == nil || d.Code != spec.ErrEffect {
		t.Fatalf("expected F4-EFFECT, got %v", d)
	}

	// Authority (F4-AUTH: T04-06, T08-11).
	if d := c.CheckAuthority("commit", "CommitPermit", "S1", nil, testSpan(2)); d == nil || d.Code != spec.ErrAuth {
		t.Fatalf("T04-06: expected F4-AUTH for missing permit, got %v", d)
	}
	wrongScope := &spec.TPermit{Kind: "CommitPermit", Scope: "S2"}
	if d := c.CheckAuthority("commit", "CommitPermit", "S1", wrongScope, testSpan(3)); d == nil || d.Code != spec.ErrAuth {
		t.Fatalf("T08-11: expected F4-AUTH for wrong scope permit, got %v", d)
	}

	// T04-07: Constant public beep on private branch -> F4-FLOW.
	secret := spec.SetLabel("Alice")
	if d := c.CheckFlow(spec.PublicLabel(), secret, spec.PublicLabel(), testSpan(4), "public beep"); d == nil || d.Code != spec.ErrFlow {
		t.Fatalf("T04-07: expected F4-FLOW, got %v", d)
	}

	// T04-08: Secret-selected closure with public latent sink -> F4-FLOW.
	fn := &spec.TFn{
		Control: spec.ControlSummary{
			CaptureLabel:  secret,
			RequiredSink:  spec.PublicLabel(),
			HasLatentSink: true,
		},
	}
	if d := c.CheckClosureCall(fn, spec.PublicLabel(), testSpan(5)); d == nil || d.Code != spec.ErrFlow {
		t.Fatalf("T04-08: expected F4-FLOW on secret-selected closure, got %v", d)
	}

	// T04-09/T04-10: Length/digest/equality taint.
	tainted := TaintLabel(spec.PublicLabel(), secret, spec.PublicLabel())
	if d := c.CheckFlow(tainted, spec.PublicLabel(), spec.PublicLabel(), testSpan(6), "length/digest"); d == nil || d.Code != spec.ErrFlow {
		t.Fatalf("T04-09/T04-10: expected F4-FLOW on tainted derived value, got %v", d)
	}

	// T04-11: Shrinking to smaller audience is allowed.
	ab := spec.SetLabel("Alice", "Bob")
	if d := c.CheckFlow(ab, spec.PublicLabel(), spec.SetLabel("Alice"), testSpan(7), "shrink"); d != nil {
		t.Fatalf("T04-11: expected shrinking {Alice,Bob} -> {Alice} to pass, got %v", d)
	}

	// Release primitive.
	ctx := NewContext(spec.PublicLabel())
	valOrig := ctx.Bind("sec", &spec.TLabeled{Inner: &spec.TPermit{Kind: "DataHandle", Scope: "S1"}, Label: secret}, "S1", "", testSpan(8))
	relOrig := ctx.Bind("rel", &spec.TPermit{Kind: "ReleasePermit", Scope: "S1", Audience: spec.PublicLabel()}, "S1", "", testSpan(9))
	outLbl, d := c.Release(ctx, valOrig, relOrig, spec.PublicLabel(), testSpan(10))
	if d != nil || !outLbl.Equal(spec.PublicLabel()) {
		t.Fatalf("expected Release to succeed to Public, got lbl=%s diag=%v", outLbl, d)
	}

	// Credential rejection.
	cred := &spec.TCredential{Scope: "S1"}
	for _, op := range []CredentialOp{CredOpPrint, CredOpSerialize, CredOpEquality, CredOpEscapeClosure} {
		if d := c.CheckCredentialUse(cred, op, testSpan(11)); d == nil || d.Code != spec.ErrFlow {
			t.Fatalf("expected F4-FLOW for credential %s, got %v", op, d)
		}
	}

	// T04-01 / T04-02: Closure captures.
	linCap := []spec.ResourceEntry{{Origin: "o1", Discipline: spec.UseLinear, Span: testSpan(12)}}
	if d := c.CheckClosureCapture(false, linCap, testSpan(13)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("T04-01: expected F4-USE for Fn capturing linear, got %v", d)
	}
	if d := c.CheckClosureCapture(true, linCap, testSpan(14)); d != nil {
		t.Fatalf("T04-02: expected Once capturing live linear to pass, got %v", d)
	}

	// T07-10: Patch composition.
	elem := &spec.TPrim{Kind: spec.PrimBool}
	p1 := &spec.TPatch{Scope: "S1", From: "r1", To: "r2", Elem: elem}
	p2 := &spec.TPatch{Scope: "S1", From: "r2", To: "r3", Elem: elem}
	pBad := &spec.TPatch{Scope: "S1", From: "r9", To: "r10", Elem: elem}
	composed, d := c.CheckPatchCompose(p1, p2, testSpan(15))
	if d != nil || composed.From != "r1" || composed.To != "r3" {
		t.Fatalf("expected valid patch composition r1->r3, got %v diag=%v", composed, d)
	}
	if _, d := c.CheckPatchCompose(p1, pBad, testSpan(16)); d == nil || d.Code != spec.ErrScope {
		t.Fatalf("T07-10: expected F4-SCOPE on non-adjacent patches, got %v", d)
	}
}

func TestAliasDisjointnessGammaBindings(t *testing.T) {
	c := NewChecker()
	ctx := NewContext(spec.PublicLabel())

	// Reusable -> linear alias overwrites Gamma entry.
	ctx.Bind("x", &spec.TPrim{Kind: spec.PrimBool}, "", "", testSpan(1))
	tOrig := ctx.Bind("t", &spec.TTicket{Mesh: "M#1", ID: "t1"}, "M#1", "pending", testSpan(2))
	if !ctx.Alias("x", "t") {
		t.Fatalf("expected Alias(x, t) to succeed")
	}
	if _, inGamma := ctx.Gamma["x"]; inGamma {
		t.Fatalf("expected stale Gamma[x] to be removed after aliasing linear binding")
	}
	if _, d := ctx.Use("x", testSpan(3), false); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE copying aliased linear binding x, got %v", d)
	}
	if _, d := ctx.Use("x", testSpan(4), true); d != nil {
		t.Fatalf("expected moving x to consume linear ticket, got %v", d)
	}
	if !ctx.Delta[tOrig].Consumed {
		t.Fatalf("expected linear ticket origin %q to be consumed via alias x", tOrig)
	}
	if _, d := ctx.Use("t", testSpan(5), true); d == nil || d.Code != spec.ErrUse || len(d.Related) == 0 {
		t.Fatalf("expected F4-USE with ConsumedAt related span moving t after x, got %v", d)
	}

	// Symmetric: affine permit -> reusable alias removes Bindings entry.
	ctx.Bind("b", &spec.TPrim{Kind: spec.PrimBool}, "", "", testSpan(6))
	ctx.Bind("p", &spec.TPermit{Kind: "SendPermit", Scope: "M#1"}, "M#1", "ready", testSpan(7))
	if !ctx.Alias("p", "b") {
		t.Fatalf("expected Alias(p, b) to succeed")
	}
	if _, inBindings := ctx.Bindings["p"]; inBindings {
		t.Fatalf("expected stale Bindings[p] to be removed after aliasing reusable binding")
	}
	if _, d := c.ApplySubmit(ctx, "p", SubmitRefused, nil, testSpan(8)); d == nil || d.Code != spec.ErrAuth {
		t.Fatalf("expected ApplySubmit on aliased non-permit reusable binding to fail F4-AUTH, got %v", d)
	}
	if _, d := c.ApplySubmit(ctx, "p", SubmitAccepted, nil, testSpan(9)); d == nil || d.Code != spec.ErrAuth {
		t.Fatalf("expected ApplySubmit(Accepted) on aliased non-permit reusable binding to fail F4-AUTH, got %v", d)
	}
}

func TestContainsCredentialCompleteTraversal(t *testing.T) {
	c := NewChecker()
	cred := &spec.TCredential{Scope: "S1"}
	unit := &spec.TPrim{Kind: spec.PrimUnit}

	cases := []struct {
		name string
		typ  spec.Type
	}{
		{"fn_ret", &spec.TFn{Params: []spec.Type{unit}, Ret: cred}},
		{"fn_param", &spec.TFn{Params: []spec.Type{cred}, Ret: unit}},
		{"nominal_type_arg", &spec.TNominal{ID: spec.NominalID{Name: "Box"}, Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindType}, Type: cred}}}},
		{"nominal_data_arg", &spec.TNominal{ID: spec.NominalID{Name: "Box"}, Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: cred}}}},
		{"nominal_row_arg", &spec.TNominal{ID: spec.NominalID{Name: "RowBox"}, Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindRow}, Row: &spec.TRecord{Fields: []spec.RowField{{Name: "c", Type: cred}}}}}}},
		{"exists_where", &spec.TExists{Binder: spec.Binder{Name: "T"}, Where: []spec.Predicate{{Kind: spec.PredCopy, TypeArg: cred}}, Body: unit}},
		{"index_key", &spec.TIndex{Key: cred, Value: unit}},
		{"index_val", &spec.TIndex{Key: unit, Value: cred}},
		{"set", &spec.TSet{Key: cred}},
		{"tree", &spec.TTree{Elem: cred}},
		{"snapshot", &spec.TSnapshot{Scope: "S1", Elem: cred}},
		{"patch", &spec.TPatch{Scope: "S1", Elem: cred}},
		{"event", &spec.TEvent{Scope: "S1", Elem: cred}},
		{"codec_elem", &spec.TCodec{Elem: cred, Alphabet: unit}},
		{"codec_alpha", &spec.TCodec{Elem: unit, Alphabet: cred}},
		{"preserved", &spec.TPreserved{Elem: cred}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !ContainsCredential(tc.typ) {
				t.Fatalf("expected ContainsCredential(%s) to be true", tc.name)
			}
			if d := c.CheckCredentialUse(tc.typ, CredOpSerialize, testSpan(1)); d == nil || d.Code != spec.ErrFlow {
				t.Fatalf("expected F4-FLOW for %s, got %v", tc.name, d)
			}
		})
	}

	// Nil row arg in TNominal must not panic and must return false.
	nilRow := &spec.TNominal{ID: spec.NominalID{Name: "EmptyRow"}, Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindRow}}}}
	if ContainsCredential(nilRow) {
		t.Fatalf("expected ContainsCredential(nilRow) to be false")
	}

	// Inspect must reject closure returning credential.
	ctx := NewContext(spec.PublicLabel())
	ctx.Bind("x", unit, "", "", testSpan(2))
	if _, d := ctx.Inspect("x", &spec.TFn{Ret: cred}, testSpan(3)); d == nil || d.Code != spec.ErrFlow {
		t.Fatalf("expected Inspect to reject TFn returning credential with F4-FLOW, got %v", d)
	}
}

func TestJoinExitsScopeTypeUsingSlotAndLabelMeet(t *testing.T) {
	c := NewChecker()
	sp := testSpan(10)

	// Linear mismatched Scope -> F4-USE.
	a := spec.NewExitState(spec.PublicLabel())
	b := spec.NewExitState(spec.PublicLabel())
	a.Live["o1"] = spec.ResourceEntry{Origin: "o1", Discipline: spec.UseLinear, Scope: "S1", Span: testSpan(1)}
	b.Live["o1"] = spec.ResourceEntry{Origin: "o1", Discipline: spec.UseLinear, Scope: "S2", Span: testSpan(2)}
	if _, d := c.JoinExits(a, b, sp); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on linear Scope mismatch, got %v", d)
	}

	// Linear mismatched Type (same State=="") -> F4-USE.
	a.Live["o1"] = spec.ResourceEntry{Origin: "o1", Discipline: spec.UseLinear, Scope: "S1", Type: &spec.TEndpoint{Circuit: "S1", State: "Wait"}, Span: testSpan(1)}
	b.Live["o1"] = spec.ResourceEntry{Origin: "o1", Discipline: spec.UseLinear, Scope: "S1", Type: &spec.TEndpoint{Circuit: "S1", State: "Done"}, Span: testSpan(2)}
	if _, d := c.JoinExits(a, b, sp); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on linear Type mismatch, got %v", d)
	}

	// Linear mismatched UsingSlot -> F4-USE.
	ep := &spec.TEndpoint{Circuit: "S1", State: "Wait"}
	a.Live["o1"] = spec.ResourceEntry{Origin: "o1", Discipline: spec.UseLinear, Scope: "S1", Type: ep, UsingSlot: 1, Span: testSpan(1)}
	b.Live["o1"] = spec.ResourceEntry{Origin: "o1", Discipline: spec.UseLinear, Scope: "S1", Type: ep, UsingSlot: 2, Span: testSpan(2)}
	if _, d := c.JoinExits(a, b, sp); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on linear UsingSlot mismatch, got %v", d)
	}

	// Affine mismatched Scope is forfeited to Dropped instead of failing.
	aAff := spec.NewExitState(spec.PublicLabel())
	bAff := spec.NewExitState(spec.PublicLabel())
	aAff.Live["p1"] = spec.ResourceEntry{Origin: "p1", Discipline: spec.UseAffine, Scope: "S1"}
	bAff.Live["p1"] = spec.ResourceEntry{Origin: "p1", Discipline: spec.UseAffine, Scope: "S2"}
	joinedAff, d := c.JoinExits(aAff, bAff, sp)
	if d != nil {
		t.Fatalf("expected affine Scope mismatch to forfeit rather than error, got %v", d)
	}
	if _, live := joinedAff.Live["p1"]; live || !reflect.DeepEqual(joinedAff.Dropped, []spec.OriginID{"p1"}) {
		t.Fatalf("expected p1 forfeited to Dropped, got live=%v dropped=%v", joinedAff.Live, joinedAff.Dropped)
	}

	// Compatible linear with different TLabeled reader sets meets labels ({Alice,Bob} ∩ {Bob,Carol} = {Bob}).
	a.Live["o1"] = spec.ResourceEntry{
		Origin:     "o1",
		Discipline: spec.UseLinear,
		Scope:      "S1",
		Type:       &spec.TLabeled{Inner: ep, Label: spec.SetLabel("Alice", "Bob")},
		UsingSlot:  1,
	}
	b.Live["o1"] = spec.ResourceEntry{
		Origin:     "o1",
		Discipline: spec.UseLinear,
		Scope:      "S1",
		Type:       &spec.TLabeled{Inner: ep, Label: spec.SetLabel("Bob", "Carol")},
		UsingSlot:  1,
	}
	joined, d := c.JoinExits(a, b, sp)
	if d != nil {
		t.Fatalf("expected compatible labeled linear join to succeed, got %v", d)
	}
	inner, lbl := spec.UnwrapLabel(joined.Live["o1"].Type)
	if !spec.EqualType(inner, ep) || !lbl.Equal(spec.SetLabel("Bob")) {
		t.Fatalf("expected joined type %s @ Bob, got %s @ %s", ep, inner, lbl)
	}
}

func TestUsingScopeDoubleRegisterAndConsumedDrain(t *testing.T) {
	ctx := NewContext(spec.PublicLabel())
	o1 := ctx.Bind("w1", &spec.TWriter{Scope: "S1"}, "S1", "open", testSpan(1))
	u := NewUsingScope(ctx)

	calls := 0
	if _, d := u.Register(o1, func(spec.OriginID) { calls++ }, testSpan(2)); d != nil {
		t.Fatalf("unexpected first Register error: %v", d)
	}
	if _, d := u.Register(o1, func(spec.OriginID) { calls++ }, testSpan(3)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on double Register, got %v", d)
	}
	// Consume o1 directly before Drain -> Drain must not run cleanup or return o1.
	if _, d := ctx.Use("w1", testSpan(4), true); d != nil {
		t.Fatalf("unexpected Use error: %v", d)
	}
	if drained := u.Drain(testSpan(5)); len(drained) != 0 || calls != 0 {
		t.Fatalf("expected Drain to skip already-consumed origin, got drained=%v calls=%d", drained, calls)
	}

	// CallStage failure restores using-registered resource so Drain cleans it up once.
	o2 := ctx.Bind("w2", &spec.TWriter{Scope: "S1"}, "S1", "open", testSpan(6))
	u2 := NewUsingScope(ctx)
	var drained2Order []spec.OriginID
	if _, d := u2.Register(o2, func(id spec.OriginID) { drained2Order = append(drained2Order, id) }, testSpan(7)); d != nil {
		t.Fatalf("unexpected Register error: %v", d)
	}
	stage := NewCallStage(ctx, testSpan(8))
	if d := stage.EvalArg("w2", testSpan(8), true); d != nil {
		t.Fatalf("unexpected EvalArg error: %v", d)
	}
	if d := stage.FailArg("PARSE_ERR", nil, true, testSpan(9)); d != nil {
		t.Fatalf("expected using-registered staged arg to pass FailArg, got %v", d)
	}
	if drained := u2.Drain(testSpan(10)); !reflect.DeepEqual(drained, []spec.OriginID{o2}) || !reflect.DeepEqual(drained2Order, []spec.OriginID{o2}) {
		t.Fatalf("expected Drain to clean up restored using-registered arg %q once, got drained=%v order=%v", o2, drained, drained2Order)
	}
}

func TestReleaseAtomicAndUnknownOrigin(t *testing.T) {
	c := NewChecker()
	ctx := NewContext(spec.PublicLabel())
	valOrig := ctx.Bind("v", &spec.TPermit{Kind: "DataHandle", Scope: "S1"}, "S1", "", testSpan(1))
	sendOrig := ctx.Bind("sp", &spec.TPermit{Kind: "SendPermit", Scope: "S1"}, "S1", "", testSpan(2))
	narrowRel := ctx.Bind("nr", &spec.TPermit{Kind: "ReleasePermit", Scope: "S1", Audience: spec.SetLabel("Alice")}, "S1", "", testSpan(3))
	pubRel := ctx.Bind("pr", &spec.TPermit{Kind: "ReleasePermit", Scope: "S1", Audience: spec.PublicLabel()}, "S1", "", testSpan(4))

	// Wrong permit kind -> F4-AUTH, neither consumed.
	if _, d := c.Release(ctx, valOrig, sendOrig, spec.PublicLabel(), testSpan(5)); d == nil || d.Code != spec.ErrAuth {
		t.Fatalf("expected F4-AUTH for SendPermit in Release, got %v", d)
	}
	if ctx.Delta[sendOrig].Consumed || ctx.Delta[valOrig].Consumed {
		t.Fatalf("expected ctx.Delta untouched after wrong-permit-kind error")
	}

	// Insufficient permit audience -> F4-FLOW, neither consumed.
	if _, d := c.Release(ctx, valOrig, narrowRel, spec.PublicLabel(), testSpan(6)); d == nil || d.Code != spec.ErrFlow {
		t.Fatalf("expected F4-FLOW for narrow ReleasePermit audience, got %v", d)
	}
	if ctx.Delta[narrowRel].Consumed || ctx.Delta[valOrig].Consumed {
		t.Fatalf("expected ctx.Delta untouched after audience error")
	}

	// Unknown non-empty valueOrigin -> F4-USE, permit untouched.
	if _, d := c.Release(ctx, "orig#999", pubRel, spec.PublicLabel(), testSpan(7)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE for unknown valueOrigin, got %v", d)
	}
	if ctx.Delta[pubRel].Consumed {
		t.Fatalf("expected pubRel untouched after unknown valueOrigin error")
	}

	// Already-consumed valueOrigin -> F4-USE, permit untouched.
	usedVal := ctx.Bind("uv", &spec.TPermit{Kind: "DataHandle", Scope: "S1"}, "S1", "", testSpan(8))
	if _, d := ctx.ConsumeOrigin(usedVal, testSpan(9), "used"); d != nil {
		t.Fatalf("unexpected ConsumeOrigin error: %v", d)
	}
	if _, d := c.Release(ctx, usedVal, pubRel, spec.PublicLabel(), testSpan(10)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE for already-consumed valueOrigin, got %v", d)
	}
	if ctx.Delta[pubRel].Consumed {
		t.Fatalf("expected pubRel untouched after consumed valueOrigin error")
	}

	// Permit and value cannot be the same origin.
	if _, d := c.Release(ctx, pubRel, pubRel, spec.PublicLabel(), testSpan(11)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE when valueOrigin == permitOrigin, got %v", d)
	}
	if ctx.Delta[pubRel].Consumed {
		t.Fatalf("expected pubRel untouched after self-release error")
	}

	// Valid release succeeds after all failed attempts and consumes both.
	if lbl, d := c.Release(ctx, valOrig, pubRel, spec.PublicLabel(), testSpan(12)); d != nil || !lbl.Equal(spec.PublicLabel()) {
		t.Fatalf("expected valid Release to succeed, got lbl=%s diag=%v", lbl, d)
	}
	if !ctx.Delta[pubRel].Consumed || !ctx.Delta[valOrig].Consumed {
		t.Fatalf("expected both pubRel and valOrig consumed after successful Release")
	}
}

func TestClosureCaptureDuplicateOrigin(t *testing.T) {
	c := NewChecker()
	dupLin := []spec.ResourceEntry{
		{Origin: "orig#1", Discipline: spec.UseLinear, Span: testSpan(1)},
		{Origin: "orig#1", Discipline: spec.UseLinear, Span: testSpan(2)},
	}
	if d := c.CheckClosureCapture(true, dupLin, testSpan(3)); d == nil || d.Code != spec.ErrUse || d.Origin != "orig#1" || len(d.Related) == 0 {
		t.Fatalf("expected F4-USE with origin/related span on duplicate linear capture, got %v", d)
	}
	dupAff := []spec.ResourceEntry{
		{Origin: "orig#2", Discipline: spec.UseAffine, Span: testSpan(4)},
		{Origin: "orig#2", Discipline: spec.UseAffine, Span: testSpan(5)},
	}
	if d := c.CheckClosureCapture(true, dupAff, testSpan(6)); d == nil || d.Code != spec.ErrUse {
		t.Fatalf("expected F4-USE on duplicate affine capture, got %v", d)
	}
	// Reusable duplicates remain allowed.
	dupReuse := []spec.ResourceEntry{
		{Origin: "orig#3", Discipline: spec.UseReusable},
		{Origin: "orig#3", Discipline: spec.UseReusable},
	}
	if d := c.CheckClosureCapture(true, dupReuse, testSpan(7)); d != nil {
		t.Fatalf("expected duplicate reusable capture to succeed, got %v", d)
	}
}

func TestScopeEscapeTVarAndExistential(t *testing.T) {
	c := NewChecker()

	// TVar(KindScope) leak.
	if d := c.CheckScopeEscape("S#1", &spec.TVar{Name: "S#1", Kind: spec.Kind{Tag: spec.KindScope}}, spec.PureEffects(), testSpan(1)); d == nil || d.Code != spec.ErrScope {
		t.Fatalf("expected F4-SCOPE for TVar(KindScope) leak, got %v", d)
	}
	// Non-scope TVar with same name is not a scope leak.
	if d := c.CheckScopeEscape("S#1", &spec.TVar{Name: "S#1", Kind: spec.Kind{Tag: spec.KindType}}, spec.PureEffects(), testSpan(2)); d != nil {
		t.Fatalf("expected non-scope TVar not to trigger F4-SCOPE, got %v", d)
	}
	// T02-11: existential scope binder matching scope must NOT suppress escape.
	exSmuggle := &spec.TExists{
		Binder: spec.Binder{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}},
		Body:   &spec.TEndpoint{Circuit: "S"},
	}
	if d := c.CheckScopeEscape("S", exSmuggle, spec.PureEffects(), testSpan(3)); d == nil || d.Code != spec.ErrScope {
		t.Fatalf("T02-11: expected F4-SCOPE on existential scope smuggling, got %v", d)
	}
	// TExists.Where predicate TypeArg mentioning scope.
	exWhere := &spec.TExists{
		Binder: spec.Binder{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}},
		Where:  []spec.Predicate{{Kind: spec.PredDrop, TypeArg: &spec.TWriter{Scope: "S#2"}}},
		Body:   &spec.TPrim{Kind: spec.PrimUnit},
	}
	if d := c.CheckScopeEscape("S#2", exWhere, spec.PureEffects(), testSpan(4)); d == nil || d.Code != spec.ErrScope {
		t.Fatalf("expected F4-SCOPE when TExists.Where mentions scope, got %v", d)
	}
	// Nil row arg in TNominal does not panic.
	nilRow := &spec.TNominal{ID: spec.NominalID{Name: "R"}, Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindRow}}}}
	if d := c.CheckScopeEscape("S#1", nilRow, spec.PureEffects(), testSpan(5)); d != nil {
		t.Fatalf("expected nil row arg not to fail, got %v", d)
	}
}

func TestCheckRetryOverflow(t *testing.T) {
	c := NewChecker()

	if d := c.CheckRetry(RetrySpec{
		MaxRetries:        math.MaxUint64,
		UncertainDelivery: true,
		AttemptAllowances: 0,
	}, testSpan(1)); d == nil || d.Code != spec.ErrRetry {
		t.Fatalf("expected F4-RETRY on MaxUint64 overflow with 0 allowances, got %v", d)
	}
	if d := c.CheckRetry(RetrySpec{
		MaxRetries:        math.MaxUint64,
		EntryResources:    []spec.OriginID{"o1"},
		AttemptAllowances: math.MaxUint64,
	}, testSpan(2)); d == nil || d.Code != spec.ErrRetry {
		t.Fatalf("expected F4-RETRY on MaxUint64 with MaxUint64 allowances (needs 2^64), got %v", d)
	}
	if d := c.CheckRetry(RetrySpec{
		MaxRetries:        math.MaxUint64 - 1,
		UncertainDelivery: true,
		AttemptAllowances: math.MaxUint64,
	}, testSpan(3)); d != nil {
		t.Fatalf("expected MaxUint64-1 retries with MaxUint64 allowances to succeed, got %v", d)
	}
}

func TestReleasePCAndNominalCredentialWrapper(t *testing.T) {
	secret := spec.SetLabel("Alice")
	cred := &spec.TCredential{Scope: "S1"}
	credBoxID := spec.NominalID{Module: "m", Name: "CredBox"}
	credBox := &spec.TNominal{ID: credBoxID, Use: spec.UseAffine}

	c := NewChecker()
	c.NominalResolver = func(n *spec.TNominal) []spec.Type {
		if n.ID == credBoxID {
			return []spec.Type{cred}
		}
		return nil
	}

	// 1. Release under secret PC to Public audience fails F4-FLOW without consuming permit or value.
	ctxPC := NewContext(secret)
	valOrig := ctxPC.Bind("v", &spec.TLabeled{Inner: &spec.TPermit{Kind: "DataHandle", Scope: "S1"}, Label: secret}, "S1", "", testSpan(1))
	relOrig := ctxPC.Bind("rel", &spec.TPermit{Kind: "ReleasePermit", Scope: "S1", Audience: spec.PublicLabel()}, "S1", "", testSpan(2))
	if _, d := c.Release(ctxPC, valOrig, relOrig, spec.PublicLabel(), testSpan(3)); d == nil || d.Code != spec.ErrFlow {
		t.Fatalf("expected F4-FLOW releasing under secret PC, got %v", d)
	}
	if ctxPC.Delta[relOrig].Consumed || ctxPC.Delta[valOrig].Consumed {
		t.Fatalf("failed Release must leave permit and value unconsumed")
	}

	// 2. Release of direct Credential or zero-arg nominal CredBox fails F4-FLOW without consuming permit.
	ctxCred := NewContext(spec.PublicLabel())
	boxOrig := ctxCred.Bind("box", &spec.TLabeled{Inner: credBox, Label: secret}, "S1", "", testSpan(4))
	rel2Orig := ctxCred.Bind("rel2", &spec.TPermit{Kind: "ReleasePermit", Scope: "S1", Audience: spec.PublicLabel()}, "S1", "", testSpan(5))
	if _, d := c.Release(ctxCred, boxOrig, rel2Orig, spec.PublicLabel(), testSpan(6)); d == nil || d.Code != spec.ErrFlow {
		t.Fatalf("expected F4-FLOW releasing zero-arg nominal CredBox, got %v", d)
	}
	if ctxCred.Delta[rel2Orig].Consumed || ctxCred.Delta[boxOrig].Consumed {
		t.Fatalf("failed credential Release must leave permit and value unconsumed")
	}

	// 3. ContainsCredentialWith detects zero-arg nominal wrapper and stays cycle-safe.
	if !ContainsCredentialWith(credBox, c.NominalResolver) {
		t.Fatalf("expected ContainsCredentialWith to detect Credential inside zero-arg CredBox")
	}
	cycID := spec.NominalID{Module: "m", Name: "Cycle"}
	cycNom := &spec.TNominal{ID: cycID}
	if ContainsCredentialWith(cycNom, func(n *spec.TNominal) []spec.Type {
		if n.ID == cycID {
			return []spec.Type{cycNom}
		}
		return nil
	}) {
		t.Fatalf("expected pure cycle without Credential to return false without infinite recursion")
	}
}
