package ir_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func spanAt(file string, line, col int) ir.Span {
	return ir.Span{
		File:  file,
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 10, Line: line, Col: col + 10},
	}
}

func TestCompleteTypeSystemAndJSONRoundTrip(t *testing.T) {
	prog := ir.NewProgram("types_showcase")
	prog.Profile.AllowFloat64 = true
	prog.Source = ir.NewSourceFile("types.fari", []byte("fari 5\nexport application types_showcase\n"))

	sp := spanAt("types.fari", 5, 1)

	astChoice := ir.TChoice("AstNode",
		ir.VariantDecl{Name: "Lit", Tag: 1, Fields: []ir.FieldDecl{{Name: "val", Type: ir.TInt64()}}, Span: sp},
		ir.VariantDecl{Name: "Add", Tag: 2, Fields: []ir.FieldDecl{
			{Name: "left", Type: ir.TRef("ast_arena", ir.TNamed("AstNode"))},
			{Name: "right", Type: ir.TRef("ast_arena", ir.TNamed("AstNode"))},
		}, Span: sp},
	)
	rec := ir.TRecord("AllTypes",
		ir.FieldDecl{Name: "b", Type: ir.TBool()},
		ir.FieldDecl{Name: "i8", Type: ir.TInt8()},
		ir.FieldDecl{Name: "i16", Type: ir.TInt16()},
		ir.FieldDecl{Name: "i32", Type: ir.TInt32()},
		ir.FieldDecl{Name: "i64", Type: ir.TInt64()},
		ir.FieldDecl{Name: "u8", Type: ir.TUInt8()},
		ir.FieldDecl{Name: "u16", Type: ir.TUInt16()},
		ir.FieldDecl{Name: "u32", Type: ir.TUInt32()},
		ir.FieldDecl{Name: "u64", Type: ir.TUInt64()},
		ir.FieldDecl{Name: "dec", Type: ir.TFixed(2, 12, ir.RoundHalfEven)},
		ir.FieldDecl{Name: "flt", Type: ir.TFloat64(ir.DefaultFloat64Policy())},
		ir.FieldDecl{Name: "ts", Type: ir.TTimestamp(ir.TimeMS)},
		ir.FieldDecl{Name: "dur", Type: ir.TDuration(ir.TimeMS)},
		ir.FieldDecl{Name: "txt", Type: ir.TUtf8(1, 64)},
		ir.FieldDecl{Name: "raw", Type: ir.TBytes(0, 128)},
		ir.FieldDecl{Name: "seq", Type: ir.TSeq(ir.TInt32(), 0, 32)},
		ir.FieldDecl{Name: "mp", Type: ir.TMap(ir.TUtf8(1, 32), ir.TInt64(), 32)},
		ir.FieldDecl{Name: "st", Type: ir.TSet(ir.TUInt32(), 16)},
		ir.FieldDecl{Name: "q", Type: ir.TQueue(ir.TUtf8(1, 32), 16)},
		ir.FieldDecl{Name: "pq", Type: ir.TPQueue(ir.TUtf8(1, 32), ir.TUInt32(), ir.OrderAsc, 16)},
		ir.FieldDecl{Name: "arena", Type: ir.TArena("ast_arena", ir.TNamed("AstNode"), 64)},
		ir.FieldDecl{Name: "opt", Type: ir.TOption(ir.TInt64())},
		ir.FieldDecl{Name: "res", Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64))},
		ir.FieldDecl{Name: "js", Type: ir.TJsonValue(16, 256)},
		ir.FieldDecl{Name: "jp", Type: ir.TJsonPresence(ir.TUtf8(0, 64))},
		ir.FieldDecl{Name: "fn", Type: ir.TClosure("tag_inc", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 16, false, ir.ClosureVariant{
			Tag:         "tag_inc",
			EnvFields:   []ir.FieldDecl{{Name: "delta", Type: ir.TInt64()}},
			MaxEnvBytes: 8,
		})},
	)

	prog.Types = []ir.TypeDecl{
		{Name: "AstNode", Export: true, Body: astChoice, Span: sp},
		{Name: "AllTypes", Export: true, Body: rec, Span: sp},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:       "identity_ok",
			Export:     true,
			IsDecision: true,
			Params:     []ir.ParamDecl{{Name: "x", Type: ir.TNamed("AllTypes"), Span: sp}},
			Return:     ir.TNamed("AllTypes"),
			Body:       ir.EVar("x", ir.TNamed("AllTypes"), sp),
			Span:       sp,
		},
	}

	res, diags := ir.Verify(prog)
	if diags.HasErrors() || !res.Valid {
		t.Fatalf("expected valid program, got diags: %v", diags)
	}
	if res.SourceDigest == "" || res.InterfaceDigest == "" || res.PlanDigest == "" {
		t.Fatalf("expected populated digests, got %+v", res)
	}

	raw, err := json.Marshal(prog)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var roundTripped ir.Program
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	res2, diags2 := ir.Verify(&roundTripped)
	if diags2.HasErrors() || !res2.Valid {
		t.Fatalf("round-tripped program failed verify: %v", diags2)
	}
	if res.InterfaceDigest != res2.InterfaceDigest || res.PlanDigest != res2.PlanDigest {
		t.Fatalf("digest mismatch after JSON round-trip: iface (%s vs %s) plan (%s vs %s)",
			res.InterfaceDigest, res2.InterfaceDigest, res.PlanDigest, res2.PlanDigest)
	}
}

func TestBoundedFoldEarlyExitAndExplain(t *testing.T) {
	prog := ir.NewProgram("health_probe")
	sp := spanAt("health.fari", 10, 1)
	sampleChoice := ir.TChoice("Sample",
		ir.VariantDecl{Name: "Healthy", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Fault", Tag: 2, Span: sp},
	)
	prog.Types = []ir.TypeDecl{{Name: "Sample", Export: true, Body: sampleChoice, Span: sp}}

	// Bounded fold over at most 64 samples: reset count on Fault, increment on Healthy,
	// early-exit via ExprFoldBreak when count reaches 3.
	foldBody := &ir.Expr{
		Kind:   ir.ExprMatch,
		Target: ir.EVar("s", ir.TNamed("Sample"), sp),
		Type:   ir.TUInt8(),
		Span:   sp,
		Arms: []ir.MatchArm{
			{
				Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Fault", Span: sp},
				Body: &ir.Expr{
					Kind:  ir.ExprFoldContinue,
					Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUInt, UintVal: 0, Type: ir.TUInt8(), Span: sp},
					Type:  ir.TUInt8(),
					Span:  sp,
				},
				Span: sp,
			},
			{
				Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Healthy", Span: sp},
				Body: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBinary(ir.OpGe,
						ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt8(), sp), ir.EUInt(1, ir.TUInt8(), sp), ir.TUInt8(), sp),
						ir.EUInt(3, ir.TUInt8(), sp),
						ir.TBool(), sp,
					),
					Then: &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EUInt(3, ir.TUInt8(), sp), Type: ir.TUInt8(), Span: sp},
					Else: &ir.Expr{
						Kind:  ir.ExprFoldContinue,
						Value: ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt8(), sp), ir.EUInt(1, ir.TUInt8(), sp), ir.TUInt8(), sp),
						Type:  ir.TUInt8(),
						Span:  sp,
					},
					Type: ir.TUInt8(),
					Span: sp,
				},
				Span: sp,
			},
		},
	}

	prog.Functions = []ir.FuncDecl{
		{
			Name:       "consecutive_healthy",
			Export:     true,
			IsDecision: true,
			Params:     []ir.ParamDecl{{Name: "samples", Type: ir.TSeq(ir.TNamed("Sample"), 0, 64), Span: sp}},
			Return:     ir.TUInt8(),
			Body: &ir.Expr{
				Kind:     ir.ExprFold,
				Target:   ir.EVar("samples", ir.TSeq(ir.TNamed("Sample"), 0, 64), sp),
				Init:     ir.EUInt(0, ir.TUInt8(), sp),
				ElemVar:  "s",
				AccVar:   "acc",
				Step:     foldBody,
				MaxSteps: 64,
				Type:     ir.TUInt8(),
				Span:     sp,
			},
			Span: sp,
		},
	}

	rep, err := ir.Explain(prog)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(rep.BoundedLoops) != 1 || !rep.BoundedLoops[0].EarlyExit || rep.BoundedLoops[0].MaxSteps != 64 {
		t.Fatalf("unexpected BoundedLoops in ExplainReport: %+v", rep.BoundedLoops)
	}
	if len(rep.Coverage) != 1 || !rep.Coverage[0].Exhaustive {
		t.Fatalf("expected exhaustive match coverage in ExplainReport: %+v", rep.Coverage)
	}
	if rep.Work.MaxSteps < 64 || rep.Work.MaxCollectionCap < 64 {
		t.Fatalf("expected work bounds >= 64, got %+v", rep.Work)
	}
}

func TestDigestsInterfaceVsBodyEdit(t *testing.T) {
	sp := spanAt("mod.fari", 1, 1)
	makeProg := func(srcText string, helperConst int64, exportRet *ir.Type) *ir.Program {
		p := ir.NewProgram("digest_test")
		p.Source = ir.NewSourceFile("mod.fari", []byte(srcText))
		p.Functions = []ir.FuncDecl{
			{
				Name:   "helper",
				Export: false,
				Return: ir.TInt64(),
				Body:   ir.EInt(helperConst, ir.TInt64(), sp),
				Span:   sp,
			},
			{
				Name:   "entry",
				Export: true,
				Return: exportRet,
				Body:   ir.EInt(1, exportRet, sp),
				Span:   sp,
			},
		}
		return p
	}

	p1 := makeProg("fari 5\nexport application digest_test\n", 10, ir.TInt64())
	p1CRLF := makeProg("\ufefffari 5\r\nexport application digest_test", 10, ir.TInt64())
	p2BodyEdit := makeProg("fari 5\nexport application digest_test\n", 99, ir.TInt64())
	p3SigEdit := makeProg("fari 5\nexport application digest_test\n", 10, ir.TInt32())

	r1, d1 := ir.Verify(p1)
	r1c, d1c := ir.Verify(p1CRLF)
	r2, d2 := ir.Verify(p2BodyEdit)
	r3, d3 := ir.Verify(p3SigEdit)
	for _, dl := range []ir.DiagList{d1, d1c, d2, d3} {
		if dl.HasErrors() {
			t.Fatalf("unexpected verify errors: %v", dl)
		}
	}

	if r1.SourceDigest == r1c.SourceDigest {
		t.Fatal("expected exact SourceDigest to differ on BOM/CRLF/newline")
	}
	if r1.CanonicalSourceDigest != r1c.CanonicalSourceDigest {
		t.Fatal("expected CanonicalSourceDigest to match after BOM/CRLF normalization")
	}
	if r1.InterfaceDigest != r2.InterfaceDigest {
		t.Fatal("expected body-only edit to preserve InterfaceDigest")
	}
	if r1.PlanDigest == r2.PlanDigest {
		t.Fatal("expected body-only edit to change PlanDigest")
	}
	if r1.InterfaceDigest == r3.InterfaceDigest {
		t.Fatal("expected exported signature change to change InterfaceDigest")
	}
}

func TestVerifyNegativeCases(t *testing.T) {
	sp := spanAt("bad.fari", 12, 5)

	cases := []struct {
		name     string
		build    func() *ir.Program
		wantCode ir.DiagCode
		wantText string
	}{
		{
			name: "unbounded_seq",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_seq")
				p.Types = []ir.TypeDecl{{Name: "S", Body: ir.TSeq(ir.TInt64(), 0, 0), Span: sp}}
				return p
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "non_arena_recursive_type",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_rec")
				p.Types = []ir.TypeDecl{{
					Name: "Node",
					Body: ir.TRecord("Node", ir.FieldDecl{Name: "next", Type: ir.TOption(ir.TNamed("Node")), Span: sp}),
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrRecur,
		},
		{
			name: "float64_without_opt_in",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_float")
				p.Types = []ir.TypeDecl{{Name: "F", Body: ir.TFloat64(ir.DefaultFloat64Policy()), Span: sp}}
				return p
			},
			wantCode: ir.ErrFloat,
		},
		{
			name: "timestamp_invalid_unit",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_unit")
				p.Types = []ir.TypeDecl{{Name: "T", Body: ir.TTimestamp("hours"), Span: sp}}
				return p
			},
			wantCode: ir.ErrUnit,
		},
		{
			name: "unordered_map_key",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_map_key")
				p.Types = []ir.TypeDecl{{Name: "M", Body: ir.TMap(ir.TJsonValue(8, 64), ir.TInt64(), 16), Span: sp}}
				return p
			},
			wantCode: ir.ErrType,
		},
		{
			name: "non_exhaustive_guarded_match",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_match")
				p.Functions = []ir.FuncDecl{{
					Name:   "f",
					Params: []ir.ParamDecl{{Name: "b", Type: ir.TBool()}},
					Return: ir.TInt64(),
					Body: &ir.Expr{
						Kind:   ir.ExprMatch,
						Target: ir.EVar("b", ir.TBool(), sp),
						Span:   sp,
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(true, sp)}, Body: ir.EInt(1, ir.TInt64(), sp), Span: sp},
							// Guarded false arm does not cover false unconditionally!
							{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(false, sp)}, Guard: ir.EBool(true, sp), Body: ir.EInt(2, ir.TInt64(), sp), Span: sp},
						},
					},
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrCover,
		},
		{
			name: "shadowed_match_arm",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_shadow")
				p.Functions = []ir.FuncDecl{{
					Name:   "f",
					Params: []ir.ParamDecl{{Name: "b", Type: ir.TBool()}},
					Return: ir.TInt64(),
					Body: &ir.Expr{
						Kind:   ir.ExprMatch,
						Target: ir.EVar("b", ir.TBool(), sp),
						Span:   sp,
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatWildcard}, Body: ir.EInt(1, ir.TInt64(), sp), Span: sp},
							{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(true, sp)}, Body: ir.EInt(2, ir.TInt64(), sp), Span: sp},
						},
					},
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrShadow,
		},
		{
			name: "linear_double_use",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_linear")
				tk := ir.TTicket("fetch", ir.TInt64())
				p.Functions = []ir.FuncDecl{{
					Name:   "f",
					Params: []ir.ParamDecl{{Name: "t", Type: tk, Span: sp}},
					Return: ir.TTuple(tk, tk),
					Body: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{ir.EVar("t", tk, sp), ir.EVar("t", tk, sp)},
						Span: sp,
					},
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrUse,
		},
		{
			name: "pure_fn_performs_effect",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_effect")
				p.Effects = []ir.EffectDecl{{
					Name: "http_get", Kind: ir.EffAwait, RequestType: ir.TUtf8(1, 64), ResultType: ir.TUtf8(0, 64),
					RequiredCapability: "net.http", MaxCalls: 1, MaxRequestBytes: 64, MaxResultBytes: 64, DeadlineMS: 500,
					Delivery: ir.DeliveryAtLeastOnceIdempotent, Span: sp,
				}}
				p.Functions = []ir.FuncDecl{{
					Name:    "pure_caller",
					Effects: nil,
					Return:  ir.TUtf8(0, 64),
					Body:    &ir.Expr{Kind: ir.ExprPerform, Effect: "http_get", Value: ir.EStr("x", 64, sp), Span: sp},
					Span:    sp,
				}}
				return p
			},
			wantCode: ir.ErrEffect,
		},
		{
			name: "at_most_once_unsafe_retry",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_retry")
				p.Effects = []ir.EffectDecl{{
					Name: "charge_card", Kind: ir.EffExternal, RequestType: ir.TUInt64(), ResultType: ir.TBool(),
					RequiredCapability: "pay", MaxCalls: 1, MaxRequestBytes: 64, MaxResultBytes: 64, DeadlineMS: 1000,
					Delivery: ir.DeliveryAtMostOnce, Retry: ir.RetryPolicy{MaxAttempts: 3, IdempotentOnly: false},
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrRetry,
		},
		{
			name: "unserializable_checkpoint_host_handle",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_ckpt")
				p.Functions = []ir.FuncDecl{
					{Name: "init", Return: ir.THostHandle("tcp_socket"), Body: nil, Span: sp},
					{Name: "step", Return: ir.TUnit(), Body: nil, Span: sp},
				}
				p.StateMachine = &ir.StateMachineSpec{
					InitFn:    "init",
					StepFn:    "step",
					StateType: ir.THostHandle("tcp_socket"),
					Budget:    ir.BudgetSpec{MaxSteps: 100, Span: sp},
					Checkpoint: ir.CheckpointSchema{
						StateType:           ir.THostHandle("tcp_socket"),
						PendingTicketsBound: 4,
						Span:                sp,
					},
					Span: sp,
				}
				return p
			},
			wantCode: ir.ErrSerializable,
		},
		{
			name: "closure_captures_host_handle",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_closure")
				hh := ir.THostHandle("grant")
				p.Functions = []ir.FuncDecl{{
					Name:   "leak",
					Params: []ir.ParamDecl{{Name: "g", Type: hh, Span: sp}},
					Return: ir.TInt64(),
					Body: &ir.Expr{
						Kind:       ir.ExprMakeClosure,
						ClosureTag: "bad_tag",
						Captures:   []ir.CaptureBinding{{Name: "g", Type: hh, Value: ir.EVar("g", hh, sp), Span: sp}},
						Body:       ir.EInt(1, ir.TInt64(), sp),
						Span:       sp,
					},
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrEscape,
		},
		{
			name: "p3_quorum_k_gt_n",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_quorum")
				p.Functions = []ir.FuncDecl{{
					Name:    "q",
					Effects: ir.NewEffectRow(string(ir.EffAwait)),
					Return:  ir.TInt64(),
					Body: &ir.Expr{
						Kind:   ir.ExprQuorum,
						Quorum: 3,
						Branches: []ir.ConcurrentBranch{
							{Name: "a", Expr: ir.EInt(1, ir.TInt64(), sp)},
							{Name: "b", Expr: ir.EInt(2, ir.TInt64(), sp)},
						},
						Span: sp,
					},
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrBound,
		},
		{
			name: "p4_migration_without_host_approval",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_mig")
				p.Stores = []ir.StoreSpec{{
					Name: "jobs", Kind: ir.StoreKV, Version: "v2",
					Entities: []ir.EntitySpec{{Name: "job", KeyType: ir.TUtf8(1, 64), ValueType: ir.TInt64(), MaxRecords: 100, Span: sp}},
					Migrations: []ir.MigrationSpec{{
						ID: "m1", FromVersion: "v1", ToVersion: "v2", RequiresHostApproval: false, Span: sp,
					}},
					Span: sp,
				}}
				return p
			},
			wantCode: ir.ErrAuth,
		},
		{
			name: "p5_static_ssr_forbids_stream",
			build: func() *ir.Program {
				p := ir.NewProgram("bad_ssr")
				p.UIs = []ir.UISpec{{
					Name:          "page",
					Interactive:   false,
					RootComponent: "root",
					Components:    []ir.UIComponentSpec{{Name: "root", StateType: ir.TUnit(), Span: sp}},
					Streams:       []ir.UIStreamSpec{{Name: "ev", Transport: ir.StreamSSE, Channel: "/events", QueueLimit: 16, Span: sp}},
					Span:          sp,
				}}
				return p
			},
			wantCode: ir.ErrEffect,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, diags := ir.Verify(tc.build())
			if res.Valid || !diags.HasErrors() {
				t.Fatalf("expected verification error %s, got valid", tc.wantCode)
			}
			if !diags.HasCode(tc.wantCode) {
				t.Fatalf("expected code %s, got diagnostics: %v", tc.wantCode, diags)
			}
			if tc.wantText != "" && !strings.Contains(diags.Error(), tc.wantText) {
				t.Fatalf("expected %q in %s", tc.wantText, diags.Error())
			}
		})
	}
}

func TestP2ThroughP7FullProgramVerify(t *testing.T) {
	sp := spanAt("job_service.fari", 1, 1)
	p := ir.NewProgram("durable_job_service")
	p.Effects = []ir.EffectDecl{
		{
			Name: "dispatch_job", Kind: ir.EffAwait, RequestType: ir.TUtf8(1, 128), ResultType: ir.TBool(),
			RequiredCapability: "worker.dispatch", MaxCalls: 10, MaxRequestBytes: 256, MaxResultBytes: 64,
			DeadlineMS: 5000, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true,
			CompensatingEffect: "cancel_job", Span: sp,
		},
		{
			Name: "cancel_job", Kind: ir.EffCompensate, RequestType: ir.TUtf8(1, 128), ResultType: ir.TUnit(),
			RequiredCapability: "worker.cancel", MaxCalls: 10, MaxRequestBytes: 256, MaxResultBytes: 64,
			DeadlineMS: 2000, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	p.Functions = []ir.FuncDecl{
		{Name: "init_sm", Export: true, Return: ir.TUInt64(), Body: ir.EUInt(0, ir.TUInt64(), sp), Span: sp},
		{
			Name: "step_sm", Export: true, Effects: ir.NewEffectRow("dispatch_job", string(ir.EffAwait), string(ir.EffCompensate), string(ir.EffClock)),
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUInt64(), Span: sp}},
			Return: ir.TUInt64(),
			Body: &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollSeqLen,
				Target: &ir.Expr{
					Kind: ir.ExprQuorum, Quorum: 2,
					Branches: []ir.ConcurrentBranch{
						{Name: "w1", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "dispatch_job", Value: ir.EStr("j1", 128, sp), Span: sp}},
						{Name: "w2", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "dispatch_job", Value: ir.EStr("j2", 128, sp), Span: sp}},
						{Name: "w3", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "dispatch_job", Value: ir.EStr("j3", 128, sp), Span: sp}},
					},
					Type: ir.TSeq(ir.TBool(), 2, 3),
					Span: sp,
				},
				Type: ir.TUInt64(),
				Span: sp,
			},
			Span: sp,
		},
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_sm", StepFn: "step_sm",
		InputType: ir.TUtf8(1, 128), StateType: ir.TUInt64(), EventType: ir.TUtf8(1, 128), ReplyType: ir.TBool(),
		Budget:     ir.BudgetSpec{MaxSteps: 1000, MaxPendingTickets: 16, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TUInt64(), PendingTicketsBound: 16, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{{
			ID: "await_worker", Name: "await_worker", PendingEffect: "dispatch_job",
			ResumeParam: "ok", ResumeType: ir.TBool(),
			LiveCaptures: []ir.FieldDecl{{Name: "step", Type: ir.TUInt64(), Span: sp}},
			Span:         sp,
		}},
		Span: sp,
	}
	p.Actors = []ir.ActorDecl{{
		Name: "worker", Export: true, StateType: ir.TUInt64(), MessageType: ir.TUtf8(1, 128), ReplyType: ir.TBool(),
		MailboxLimit: 64, Backpressure: ir.BackpressureReject, PerSenderOrder: true,
		Budget: ir.BudgetSpec{MaxSteps: 512, Span: sp}, Span: sp,
	}}
	p.Supervisors = []ir.SupervisorSpec{{
		Name: "worker_sup", Export: true, Strategy: ir.SuperviseOneForOne, MaxRestarts: 3, WindowMS: 10000,
		EpochIncrementOnRestart: true, OnExhausted: "escalate",
		Children: []ir.SupervisedChildSpec{{Name: "w1", Actor: "worker", Restart: ir.RestartTransient, ShutdownDeadlineMS: 1000, Span: sp}},
		Span:     sp,
	}}
	p.Stores = []ir.StoreSpec{{
		Name: "job_store", Kind: ir.StoreKV, Version: "v1",
		Entities:   []ir.EntitySpec{{Name: "jobs", KeyType: ir.TUtf8(1, 64), ValueType: ir.TUInt64(), MaxRecords: 1024, Span: sp}},
		Migrations: []ir.MigrationSpec{{ID: "m1", FromVersion: "v0", ToVersion: "v1", RequiresHostApproval: true, Reversible: true, Span: sp}},
		Span:       sp,
	}}
	p.Services = []ir.ServiceSpec{{
		Name: "job_api", Version: "v1", StoreRef: "job_store",
		Routes: []ir.RouteSpec{{Name: "submit", Method: "POST", Path: "/jobs", InputType: ir.TUtf8(1, 128), OutputType: ir.TUInt64(), ErrorType: ir.TUtf8(0, 64), HandlerFn: "step_sm", Span: sp}},
		Span:   sp,
	}}
	p.Workflows = []ir.WorkflowSpec{{
		Name: "job_wf", InputType: ir.TUtf8(1, 128), StateType: ir.TUInt64(), OutputType: ir.TBool(),
		Steps:      []ir.WorkflowStepSpec{{Name: "run", Fn: "step_sm", Compensator: "cancel_job", Retry: ir.RetryPolicy{MaxAttempts: 2, IdempotentOnly: true}, Span: sp}},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TUInt64(), PendingTicketsBound: 8, RequireExactPins: true, Span: sp},
		Span:       sp,
	}}
	p.Protocols = []ir.ProtocolSpec{{
		Name: "job_proto", Roles: []string{"client", "service"}, InitialState: "idle", Terminals: []string{"done"},
		Transitions: []ir.ProtocolTransition{{From: "idle", Sender: "client", Receiver: "service", MessageName: "submit", PayloadType: ir.TUtf8(1, 128), To: "done", Span: sp}},
		Span:        sp,
	}}
	p.CLIs = []ir.CLISpec{{Name: "jobctl", Commands: []ir.CLICommandSpec{{Name: "submit", HandlerFn: "step_sm", RouteRef: "submit", Span: sp}}, Span: sp}}
	p.Clients = []ir.ClientSpec{{Name: "job_client", TargetService: "job_api", Endpoints: []ir.ClientEndpointSpec{{Name: "submit", RouteRef: "submit", InputType: ir.TUtf8(1, 128), OutputType: ir.TUInt64(), Span: sp}}, Span: sp}}
	p.UIs = []ir.UISpec{{
		Name: "inspector", Interactive: true, RootComponent: "graph", EscapeHTML: true, KeyboardNav: true, ReducedMotion: true,
		Components: []ir.UIComponentSpec{{
			Name: "graph", StateType: ir.TUInt64(), KeyedPatching: true,
			View: &ir.VNodeSpec{
				Kind: ir.VNodeVirtualList,
				VirtualList: &ir.VirtualListSpec{
					ItemVar: "ev", ItemHeightPX: 24, ViewportItems: 20, Overscan: 5, MaxItems: 1000,
					Template: &ir.VNodeSpec{Kind: ir.VNodeText, Text: "step", Span: sp},
					Span:     sp,
				},
				Span: sp,
			},
			Span: sp,
		}},
		Streams: []ir.UIStreamSpec{{Name: "replay", Transport: ir.StreamSSE, Channel: "/replay", EventType: ir.TUInt64(), QueueLimit: 64, SequenceOrdered: true, Span: sp}},
		Styles:  []ir.StyleSheetSpec{{Name: "theme", Scope: "inspector", ReducedMotionSupport: true, Rules: []ir.StyleRuleSpec{{Selector: ".node", Properties: map[string]string{"color": "blue"}}}, Span: sp}},
		Span:    sp,
	}}
	p.Generators = []ir.GeneratorSpec{{Name: "gen_u64", Kind: ir.GenIntRange, OutputType: ir.TUInt64(), MinInt: 0, MaxInt: 100, Span: sp}}
	p.Properties = []ir.PropertySpec{{
		Name: "prop_step", Quantifiers: []ir.GeneratorBinding{{Name: "x", Generator: "gen_u64", Type: ir.TUInt64(), Span: sp}},
		Invariant: ir.EBool(true, sp), MaxCases: 100, ShrinkMaxSteps: 50, VirtualClock: true, Differential: true, Span: sp,
	}}
	p.Scenarios = []ir.ScenarioSpec{{
		Name: "crash_replay", EntryFn: "step_sm", Seed: 42,
		Faults:     []ir.FaultInjectionSpec{{AtStep: 1, Kind: ir.FaultCrashRestart, Span: sp}},
		Assertions: []ir.ScenarioAssertion{{Name: "ok", Expr: ir.EBool(true, sp), Span: sp}},
		Span:       sp,
	}}

	res, diags := ir.Verify(p)
	if diags.HasErrors() || !res.Valid {
		t.Fatalf("expected full P2-P7 program valid, got: %v", diags)
	}
	if len(res.Explain.Checkpoints) != 2 {
		t.Fatalf("expected 2 checkpoint explanations (state_machine + continuation), got %+v", res.Explain.Checkpoints)
	}
}

func TestExprPropagationRepeatCollectionsRegexTimeJson(t *testing.T) {
	sp := spanAt("ops.fari", 20, 3)
	p := ir.NewProgram("ops_suite")
	resT := ir.TResult(ir.TUInt64(), ir.TUtf8(0, 64))

	p.Functions = []ir.FuncDecl{
		{
			Name:   "parse_and_add",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "raw", Type: ir.TBytes(0, 64), Span: sp},
				{Name: "ts", Type: ir.TTimestamp(ir.TimeMS), Span: sp},
				{Name: "dur", Type: ir.TDuration(ir.TimeMS), Span: sp},
				{Name: "jp", Type: ir.TJsonPresence(ir.TUtf8(0, 32)), Span: sp},
			},
			Return: resT,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind:  ir.StmtLet,
						Name:  "txt",
						Type:  ir.TUtf8(0, 64),
						Value: &ir.Expr{Kind: ir.ExprPropagate, Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrFromBytes, Args: []*ir.Expr{ir.EVar("raw", ir.TBytes(0, 64), sp)}, Type: ir.TResult(ir.TUtf8(0, 64), ir.TUtf8(0, 64)), Span: sp}, Span: sp},
						Span:  sp,
					},
					{
						Kind:  ir.StmtLet,
						Name:  "ok_re",
						Type:  ir.TBool(),
						Value: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `^[a-z0-9_]+$`, MaxInputBytes: 64, MaxSteps: 128, Args: []*ir.Expr{ir.EVar("txt", ir.TUtf8(0, 64), sp)}, Span: sp},
						Span:  sp,
					},
					{
						Kind:  ir.StmtLet,
						Name:  "next_ts",
						Type:  ir.TTimestamp(ir.TimeMS),
						Value: &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeAdd, TimeUnit: ir.TimeMS, Args: []*ir.Expr{ir.EVar("ts", ir.TTimestamp(ir.TimeMS), sp), ir.EVar("dur", ir.TDuration(ir.TimeMS), sp)}, Type: ir.TTimestamp(ir.TimeMS), Span: sp},
						Span:  sp,
					},
					{
						Kind: ir.StmtLet,
						Name: "status",
						Type: ir.TUInt64(),
						Value: &ir.Expr{
							Kind: ir.ExprMatch, Target: ir.EVar("jp", ir.TJsonPresence(ir.TUtf8(0, 32)), sp), Span: sp,
							Arms: []ir.MatchArm{
								{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing}, Body: ir.EUInt(0, ir.TUInt64(), sp), Span: sp},
								{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull}, Body: ir.EUInt(1, ir.TUInt64(), sp), Span: sp},
								{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, Name: "value", Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EUInt(2, ir.TUInt64(), sp), Span: sp},
							},
						},
						Span: sp,
					},
				},
				Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("status", ir.TUInt64(), sp), Type: resT, Span: sp},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "bounded_repeat",
			Export: true,
			Return: ir.TUInt64(),
			Body: &ir.Expr{
				Kind:     ir.ExprRepeat,
				Label:    "loop",
				MaxIters: 16,
				Inits:    []ir.LetBinding{{Name: "i", Type: ir.TUInt64(), Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp}},
				Body:     &ir.Expr{Kind: ir.ExprBreak, Label: "loop", Value: ir.EVar("i", ir.TUInt64(), sp), Type: ir.TUInt64(), Span: sp},
				Type:     ir.TUInt64(),
				Span:     sp,
			},
			Span: sp,
		},
		{
			Name:    "bounded_rec",
			Export:  true,
			MaxWork: 32,
			Params:  []ir.ParamDecl{{Name: "n", Type: ir.TUInt64(), Span: sp}},
			Return:  ir.TUInt64(),
			Body:    ir.ECall("bounded_rec", ir.TUInt64(), sp, ir.EVar("n", ir.TUInt64(), sp)),
			Span:    sp,
		},
	}

	res, diags := ir.Verify(p)
	if diags.HasErrors() || !res.Valid {
		t.Fatalf("expected valid ops program, got: %v", diags)
	}

	// Negative checks for ?, TimeUnit mismatch, invalid regex, linear branch mismatch, unbounded recursion.
	neg := []struct {
		name string
		fn   ir.FuncDecl
		code ir.DiagCode
	}{
		{
			name: "propagate_in_non_result_fn",
			fn: ir.FuncDecl{
				Name:   "bad_q",
				Return: ir.TUInt64(),
				Body:   &ir.Expr{Kind: ir.ExprPropagate, Value: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EUInt(1, ir.TUInt64(), sp), Type: resT, Span: sp}, Span: sp},
				Span:   sp,
			},
			code: ir.ErrType,
		},
		{
			name: "time_unit_mismatch",
			fn: ir.FuncDecl{
				Name:   "bad_time",
				Return: ir.TTimestamp(ir.TimeMS),
				Body: &ir.Expr{
					Kind: ir.ExprTimeOp, TimeOp: ir.TimeAdd, TimeUnit: ir.TimeMS,
					Args: []*ir.Expr{
						{Kind: ir.ExprConst, ConstKind: ir.ConstTimestamp, TimeUnit: ir.TimeMS, Type: ir.TTimestamp(ir.TimeMS), Span: sp},
						{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, TimeUnit: ir.TimeS, Type: ir.TDuration(ir.TimeS), Span: sp},
					},
					Type: ir.TTimestamp(ir.TimeMS), Span: sp,
				},
				Span: sp,
			},
			code: ir.ErrUnit,
		},
		{
			name: "invalid_regex_pattern",
			fn: ir.FuncDecl{
				Name:   "bad_regex",
				Return: ir.TBool(),
				Body:   &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: "[unclosed", MaxInputBytes: 64, MaxSteps: 32, Span: sp},
				Span:   sp,
			},
			code: ir.ErrSyntax,
		},
		{
			name: "unbounded_recursion",
			fn: ir.FuncDecl{
				Name:   "unbounded_rec",
				Return: ir.TUInt64(),
				Body:   ir.ECall("unbounded_rec", ir.TUInt64(), sp),
				Span:   sp,
			},
			code: ir.ErrRecur,
		},
		{
			name: "linear_branch_mismatch",
			fn: ir.FuncDecl{
				Name:   "bad_branch",
				Params: []ir.ParamDecl{{Name: "tk", Type: ir.TTicket("e", ir.TUnit()), Span: sp}},
				Return: ir.TUnit(),
				Body: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBool(true, sp),
					Then: &ir.Expr{Kind: ir.ExprDrop, Name: "tk", Type: ir.TUnit(), Span: sp}, // wait linear drop fails + branch mismatch
					Else: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp},
					Span: sp,
				},
				Span: sp,
			},
			code: ir.ErrUse,
		},
		{
			name: "record_update_on_bool",
			fn: ir.FuncDecl{
				Name:   "bad_rec_update_bool",
				Return: ir.TBool(),
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: ir.EBool(true, sp),
					Fields: []ir.FieldInit{{Name: "x", Value: ir.EBool(false, sp), Span: sp}},
					Type:   ir.TBool(),
					Span:   sp,
				},
				Span: sp,
			},
			code: ir.ErrType,
		},
		{
			name: "option_none_annotated_bool",
			fn: ir.FuncDecl{
				Name:   "bad_none_bool",
				Return: ir.TBool(),
				Body: &ir.Expr{
					Kind: ir.ExprOptionNone,
					Type: ir.TBool(),
					Span: sp,
				},
				Span: sp,
			},
			code: ir.ErrType,
		},
		{
			name: "result_ok_annotated_bool",
			fn: ir.FuncDecl{
				Name:   "bad_ok_bool",
				Return: ir.TBool(),
				Body: &ir.Expr{
					Kind:  ir.ExprResultOk,
					Value: ir.EBool(true, sp),
					Type:  ir.TBool(),
					Span:  sp,
				},
				Span: sp,
			},
			code: ir.ErrType,
		},
		{
			name: "result_ok_payload_mismatch",
			fn: ir.FuncDecl{
				Name:   "bad_ok_payload",
				Return: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
				Body: &ir.Expr{
					Kind:  ir.ExprResultOk,
					Value: ir.EBool(true, sp),
					Type:  ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
					Span:  sp,
				},
				Span: sp,
			},
			code: ir.ErrType,
		},
		{
			name: "result_err_payload_mismatch",
			fn: ir.FuncDecl{
				Name:   "bad_err_payload",
				Return: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
				Body: &ir.Expr{
					Kind:  ir.ExprResultErr,
					Value: ir.EInt(42, ir.TInt64(), sp),
					Type:  ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
					Span:  sp,
				},
				Span: sp,
			},
			code: ir.ErrType,
		},
		{
			name: "if_missing_else_on_bool_fn",
			fn: ir.FuncDecl{
				Name:   "bad_if_no_else",
				Return: ir.TBool(),
				Body: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBool(false, sp),
					Then: ir.EBool(true, sp),
					Else: nil,
					Span: sp,
				},
				Span: sp,
			},
			code: ir.ErrType,
		},
		{
			name: "if_missing_else_annotated_bool",
			fn: ir.FuncDecl{
				Name:   "bad_if_annotated_bool",
				Return: ir.TBool(),
				Body: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBool(false, sp),
					Then: ir.EBool(true, sp),
					Else: nil,
					Type: ir.TBool(),
					Span: sp,
				},
				Span: sp,
			},
			code: ir.ErrType,
		},
		{
			name: "conditional_linear_move_missing_else_then_reuse",
			fn: ir.FuncDecl{
				Name:   "bad_cond_move_linear",
				Params: []ir.ParamDecl{{Name: "tk", Type: ir.TTicket("e", ir.TUnit()), Span: sp}},
				Return: ir.TUnit(),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtExpr,
							Expr: &ir.Expr{
								Kind: ir.ExprIf,
								Cond: ir.EBool(true, sp),
								Then: &ir.Expr{Kind: ir.ExprMove, Name: "tk", Type: ir.TTicket("e", ir.TUnit()), Span: sp},
								Else: nil,
								Span: sp,
							},
							Span: sp,
						},
					},
					Body: &ir.Expr{Kind: ir.ExprMove, Name: "tk", Type: ir.TTicket("e", ir.TUnit()), Span: sp},
					Span: sp,
				},
				Span: sp,
			},
			code: ir.ErrUse,
		},
		{
			name: "conditional_affine_move_missing_else_then_reuse",
			fn: ir.FuncDecl{
				Name:   "bad_cond_move_affine",
				Params: []ir.ParamDecl{{Name: "aff", Type: ir.TVar("A", ir.UseAffine), Span: sp}},
				Return: ir.TVar("A", ir.UseAffine),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtIf,
							Cond: ir.EBool(true, sp),
							Then: []*ir.Stmt{{
								Kind: ir.StmtExpr,
								Expr: &ir.Expr{Kind: ir.ExprMove, Name: "aff", Type: ir.TVar("A", ir.UseAffine), Span: sp},
								Span: sp,
							}},
							Span: sp,
						},
					},
					Body: &ir.Expr{Kind: ir.ExprMove, Name: "aff", Type: ir.TVar("A", ir.UseAffine), Span: sp},
					Span: sp,
				},
				Span: sp,
			},
			code: ir.ErrUse,
		},
	}
	for _, tc := range neg {
		t.Run(tc.name, func(t *testing.T) {
			np := ir.NewProgram("neg_" + tc.name)
			np.Functions = []ir.FuncDecl{tc.fn}
			_, nd := ir.Verify(np)
			if !nd.HasCode(tc.code) {
				t.Fatalf("expected %s, got %v", tc.code, nd)
			}
		})
	}

	// Verify statement-form If yielding Unit without Else passes when no ownership is violated.
	unitIfProg := ir.NewProgram("unit_if_ok")
	unitIfProg.Functions = []ir.FuncDecl{{
		Name:   "stmt_if_unit",
		Return: ir.TUnit(),
		Body: &ir.Expr{
			Kind: ir.ExprIf,
			Cond: ir.EBool(false, sp),
			Then: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp},
			Else: nil,
			Span: sp,
		},
		Span: sp,
	}}
	if _, d := ir.Verify(unitIfProg); d.HasErrors() {
		t.Fatalf("expected statement-form Unit if without Else valid, got %v", d)
	}

	// Also verify RecordUpdate valid + unknown field + duplicate field + type mismatch on real Record.
	recT := ir.TRecord("Point",
		ir.FieldDecl{Name: "x", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "y", Type: ir.TInt64(), Span: sp},
	)
	recProg := func(fields []ir.FieldInit) *ir.Program {
		rp := ir.NewProgram("rec_update_check")
		rp.Types = []ir.TypeDecl{{Name: "Point", Body: recT, Span: sp}}
		rp.Functions = []ir.FuncDecl{{
			Name:   "mv",
			Params: []ir.ParamDecl{{Name: "pt", Type: ir.TNamed("Point"), Span: sp}},
			Return: ir.TNamed("Point"),
			Body: &ir.Expr{
				Kind:   ir.ExprRecordUpdate,
				Target: ir.EVar("pt", ir.TNamed("Point"), sp),
				Fields: fields,
				Type:   ir.TNamed("Point"),
				Span:   sp,
			},
			Span: sp,
		}}
		return rp
	}
	if _, d := ir.Verify(recProg([]ir.FieldInit{{Name: "x", Value: ir.EInt(10, ir.TInt64(), sp), Span: sp}})); d.HasErrors() {
		t.Fatalf("expected valid record update, got %v", d)
	}
	if _, d := ir.Verify(recProg([]ir.FieldInit{{Name: "z", Value: ir.EInt(10, ir.TInt64(), sp), Span: sp}})); !d.HasCode(ir.ErrType) {
		t.Fatalf("expected F5-TYPE for unknown field in record update, got %v", d)
	}
	if _, d := ir.Verify(recProg([]ir.FieldInit{
		{Name: "x", Value: ir.EInt(10, ir.TInt64(), sp), Span: sp},
		{Name: "x", Value: ir.EInt(20, ir.TInt64(), sp), Span: sp},
	})); !d.HasCode(ir.ErrKind) {
		t.Fatalf("expected F5-KIND for duplicate field in record update, got %v", d)
	}
	if _, d := ir.Verify(recProg([]ir.FieldInit{{Name: "x", Value: ir.EBool(true, sp), Span: sp}})); !d.HasCode(ir.ErrType) {
		t.Fatalf("expected F5-TYPE for wrong field type in record update, got %v", d)
	}
}

func TestMissingMandatoryOperands(t *testing.T) {
	spParent := spanAt("missing_ops.fari", 44, 7)
	spOther := spanAt("missing_ops.fari", 10, 1)
	recT := ir.TRecord("Pt", ir.FieldDecl{Name: "x", Type: ir.TInt64(), Span: spOther})
	optT := ir.TOption(ir.TInt64())
	resT := ir.TResult(ir.TInt64(), ir.TUtf8(0, 64))
	allEff := ir.NewEffectRow("eff", string(ir.EffCheckpoint), string(ir.EffAwait), string(ir.EffSend), string(ir.EffClock), string(ir.EffCompensate))

	cases := []struct {
		name    string
		ret     *ir.Type
		effects ir.EffectRow
		params  []ir.ParamDecl
		body    *ir.Expr
	}{
		{
			name: "if_nil_cond_in_bool_fn",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprIf, Cond: nil, Then: ir.EBool(true, spOther), Else: ir.EBool(false, spOther), Span: spParent},
		},
		{
			name: "if_nil_then",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprIf, Cond: ir.EBool(true, spOther), Then: nil, Else: ir.EBool(false, spOther), Span: spParent},
		},
		{
			name: "let_nil_value",
			ret:  ir.TUnit(),
			body: &ir.Expr{Kind: ir.ExprLet, Name: "x", Value: nil, Span: spParent},
		},
		{
			name: "match_nil_scrutinee",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprMatch, Target: nil, Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatWildcard}, Body: ir.EBool(true, spOther), Span: spOther}}, Span: spParent},
		},
		{
			name: "tuple_index_nil_target",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprTupleIndex, Target: nil, Index: 0, Span: spParent},
		},
		{
			name: "field_nil_target",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprField, Target: nil, Field: "x", Span: spParent},
		},
		{
			name: "record_update_nil_target",
			ret:  recT,
			body: &ir.Expr{Kind: ir.ExprRecordUpdate, Target: nil, Fields: []ir.FieldInit{{Name: "x", Value: ir.EInt(1, ir.TInt64(), spOther), Span: spOther}}, Span: spParent},
		},
		{
			name: "option_some_nil_value",
			ret:  optT,
			body: &ir.Expr{Kind: ir.ExprOptionSome, Value: nil, Span: spParent},
		},
		{
			name: "option_is_some_nil_target",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprOptionIsSome, Target: nil, Span: spParent},
		},
		{
			name: "option_unwrap_or_nil_target",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: nil, Value: ir.EInt(0, ir.TInt64(), spOther), Span: spParent},
		},
		{
			name: "option_unwrap_or_nil_fallback",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: &ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EInt(1, ir.TInt64(), spOther), Span: spOther}, Value: nil, Span: spParent},
		},
		{
			name: "result_ok_nil_value",
			ret:  resT,
			body: &ir.Expr{Kind: ir.ExprResultOk, Value: nil, Span: spParent},
		},
		{
			name: "result_err_nil_value",
			ret:  resT,
			body: &ir.Expr{Kind: ir.ExprResultErr, Value: nil, Span: spParent},
		},
		{
			name: "propagate_nil_value",
			ret:  resT,
			body: &ir.Expr{Kind: ir.ExprPropagate, Value: nil, Span: spParent},
		},
		{
			name: "unary_not_nil_operand",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNot, Value: nil, Span: spParent},
		},
		{
			name: "binary_eq_nil_both",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpEq, Left: nil, Right: nil, Span: spParent},
		},
		{
			name: "binary_add_nil_right",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpAdd, Left: ir.EInt(1, ir.TInt64(), spOther), Right: nil, Span: spParent},
		},
		{
			name: "cast_nil_value",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprCast, Value: nil, Type: ir.TInt64(), Span: spParent},
		},
		{
			name: "fold_nil_target",
			ret:  ir.TUInt64(),
			body: &ir.Expr{Kind: ir.ExprFold, Target: nil, Init: ir.EUInt(0, ir.TUInt64(), spOther), Step: ir.EUInt(1, ir.TUInt64(), spOther), MaxSteps: 4, Span: spParent},
		},
		{
			name: "fold_nil_step",
			ret:  ir.TUInt64(),
			body: &ir.Expr{Kind: ir.ExprFold, Target: &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 4, Type: ir.TSeq(ir.TUInt64(), 0, 4), Span: spOther}, Init: ir.EUInt(0, ir.TUInt64(), spOther), Step: nil, MaxSteps: 4, Span: spParent},
		},
		{
			name: "repeat_nil_body",
			ret:  ir.TUInt64(),
			body: &ir.Expr{Kind: ir.ExprRepeat, MaxIters: 4, Body: nil, Span: spParent},
		},
		{
			name: "collection_seq_len_nil_target",
			ret:  ir.TUInt64(),
			body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: nil, Span: spParent},
		},
		{
			name:   "collection_map_put_missing_args",
			ret:    ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8),
			params: []ir.ParamDecl{{Name: "m", Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8), Span: spOther}},
			body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m", ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8), spOther), Span: spParent},
		},
		{
			name: "string_byte_len_nil_target",
			ret:  ir.TUInt64(),
			body: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Span: spParent},
		},
		{
			name: "string_contains_missing_second_arg",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrContains, Target: ir.EStr("abc", 16, spOther), Span: spParent},
		},
		{
			name: "bytes_len_nil_target",
			ret:  ir.TUInt64(),
			body: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesLen, Span: spParent},
		},
		{
			name: "regex_match_nil_text",
			ret:  ir.TBool(),
			body: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `^a+$`, MaxInputBytes: 32, MaxSteps: 32, Span: spParent},
		},
		{
			name: "json_encode_nil_input",
			ret:  ir.TUtf8(0, 64),
			body: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Type: ir.TUtf8(0, 64), Span: spParent},
		},
		{
			name: "time_compare_nil_operands",
			ret:  ir.TInt8(),
			body: &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeCompare, Span: spParent},
		},
		{
			name: "make_closure_nil_body",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprMakeClosure, ClosureTag: "tag", Body: nil, Span: spParent},
		},
		{
			name: "call_closure_nil_target",
			ret:  ir.TInt64(),
			body: &ir.Expr{Kind: ir.ExprCallClosure, Target: nil, Span: spParent},
		},
		{
			name:    "checkpoint_nil_value",
			ret:     ir.TUnit(),
			effects: allEff,
			body:    &ir.Expr{Kind: ir.ExprCheckpoint, Value: nil, Span: spParent},
		},
		{
			name:    "send_nil_target",
			ret:     ir.TUnit(),
			effects: allEff,
			body:    &ir.Expr{Kind: ir.ExprSend, Target: nil, Value: ir.EBool(true, spOther), Span: spParent},
		},
		{
			name:    "deadline_nil_duration",
			ret:     ir.TBool(),
			effects: allEff,
			body:    &ir.Expr{Kind: ir.ExprDeadline, Value: nil, Body: ir.EBool(true, spOther), Span: spParent},
		},
		{
			name:    "retry_nil_body",
			ret:     ir.TBool(),
			effects: allEff,
			body:    &ir.Expr{Kind: ir.ExprRetry, RetryPolicy: &ir.RetryPolicy{MaxAttempts: 2, IdempotentOnly: true}, Body: nil, Span: spParent},
		},
		{
			name:    "cancel_nil_target",
			ret:     ir.TUnit(),
			effects: allEff,
			body:    &ir.Expr{Kind: ir.ExprCancel, Target: nil, Span: spParent},
		},
		{
			name: "stmt_if_nil_cond",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtIf, Cond: nil, Span: spParent}},
				Span:  spOther,
			},
		},
		{
			name: "stmt_let_nil_value",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "x", Value: nil, Span: spParent}},
				Span:  spOther,
			},
		},
		{
			name: "stmt_expr_nil_expr",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: nil, Span: spParent}},
				Span:  spOther,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("missing_" + tc.name)
			p.Effects = []ir.EffectDecl{{
				Name: "eff", Kind: ir.EffAwait, RequestType: ir.TBool(), ResultType: ir.TBool(),
				RequiredCapability: "cap", MaxCalls: 1, MaxRequestBytes: 64, MaxResultBytes: 64, DeadlineMS: 1000,
				Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: spOther,
			}}
			p.Functions = []ir.FuncDecl{{
				Name:    "f",
				Params:  tc.params,
				Return:  tc.ret,
				Effects: tc.effects,
				Body:    tc.body,
				Span:    spOther,
			}}
			res, diags := ir.Verify(p)
			if res.Valid || !diags.HasCode(ir.ErrType) {
				t.Fatalf("expected F5-TYPE for %s, got valid=%v diags=%v", tc.name, res.Valid, diags)
			}
			matchedSpan := false
			for _, d := range diags {
				if d.Code == ir.ErrType && d.Span == spParent {
					matchedSpan = true
					break
				}
			}
			if !matchedSpan {
				t.Fatalf("expected F5-TYPE diagnostic at parent span %s for %s, got %v", spParent, tc.name, diags)
			}
		})
	}
}
