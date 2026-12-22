package eval_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestAllBudgetAxesCallDepthMemoryOutputBytesAndEffectLimits(t *testing.T) {
	sp := testSpan("budgets.fari", 1, 1)
	prog := ir.NewProgram("budgets_prog")
	prog.Effects = []ir.EffectDecl{{
		Name: "ping", Kind: ir.EffExternal,
		RequestType: ir.TUtf8(0, 64), ResultType: ir.TUtf8(0, 64),
		RequiredCapability: "net:ping", MaxCalls: 1, MaxRequestBytes: 32, MaxResultBytes: 24, DeadlineMS: 1000,
		Retry: ir.RetryPolicy{MaxAttempts: 1}, Delivery: ir.DeliveryAtMostOnce, Span: sp,
	}}
	prog.Functions = []ir.FuncDecl{
		{Name: "leaf", Return: ir.TInt64(), Body: ir.EInt(1, ir.TInt64(), sp), Span: sp},
		{Name: "mid", Return: ir.TInt64(), Body: ir.ECall("leaf", ir.TInt64(), sp), Span: sp},
		{Name: "top", Export: true, Return: ir.TInt64(), Body: ir.ECall("mid", ir.TInt64(), sp), Span: sp},
		{
			Name: "big_out", Export: true,
			Return: ir.TUtf8(0, 128),
			Body:   ir.EStr("0123456789abcdef0123456789abcdef", 128, sp),
			Span:   sp,
		},
		{
			Name: "two_pings", Export: true,
			Effects: ir.NewEffectRow("ping"),
			Params:  []ir.ParamDecl{{Name: "msg", Type: ir.TUtf8(0, 64), Span: sp}},
			Return:  ir.TUtf8(0, 64),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "ping", Value: ir.EVar("msg", ir.TUtf8(0, 64), sp), Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprPerform, Effect: "ping", Value: ir.EVar("msg", ir.TUtf8(0, 64), sp), Span: sp},
				Span: sp,
			},
			Span: sp,
		},
	}

	// 1. Call depth limit (top -> mid -> leaf = depth 3; limit 2 rejects!).
	limDepth := eval.DefaultLimits()
	limDepth.MaxCallDepth = 2
	if _, err := eval.EvalFunc(prog, "top", nil, &eval.EvalOptions{Limits: &limDepth}); err == nil {
		t.Fatal("expected ErrCallDepthExceeded")
	} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrCallDepthExceeded {
		t.Fatalf("want ErrCallDepthExceeded, got %s (%v)", code, err)
	}
	limDepth.MaxCallDepth = 3
	if res, err := eval.EvalFunc(prog, "top", nil, &eval.EvalOptions{Limits: &limDepth}); err != nil || res.Usage.PeakCallDepth != 3 {
		t.Fatalf("want depth 3 success, got peak=%d err=%v", res.Usage.PeakCallDepth, err)
	}

	// 2. Memory allocation limit.
	limMem := eval.DefaultLimits()
	limMem.MaxAllocBytes = 20
	if _, err := eval.EvalFunc(prog, "big_out", nil, &eval.EvalOptions{Limits: &limMem}); err == nil {
		t.Fatal("expected ErrMemoryExceeded")
	} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrMemoryExceeded {
		t.Fatalf("want ErrMemoryExceeded, got %s (%v)", code, err)
	}

	// 3. Output byte limit.
	limOut := eval.DefaultLimits()
	limOut.MaxOutputBytes = 20
	if _, err := eval.EvalFunc(prog, "big_out", nil, &eval.EvalOptions{Limits: &limOut}); err == nil {
		t.Fatal("expected ErrOutputBytesExceeded")
	} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrOutputBytesExceeded {
		t.Fatalf("want ErrOutputBytesExceeded, got %s (%v)", code, err)
	}

	// 4. Effect MaxCalls (1) & MaxRequestBytes (32) & MaxResultBytes (24).
	stub := func(req eval.EffectRequest) (eval.Value, error) { return eval.StringVal("ok"), nil }
	if _, err := eval.EvalFunc(prog, "two_pings", []eval.Value{eval.StringVal("hi")}, &eval.EvalOptions{
		Capabilities: map[string]bool{"net:ping": true}, EffectStub: stub,
	}); err == nil {
		t.Fatal("expected ErrEffectLimitExceeded on 2nd ping when MaxCalls=1")
	} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrEffectLimitExceeded {
		t.Fatalf("want ErrEffectLimitExceeded, got %s", code)
	}
	// Oversized request (> 32 ApproxBytes: 16 + 20 = 36 > 32).
	if _, err := eval.EvalFunc(prog, "two_pings", []eval.Value{eval.StringVal("01234567890123456789")}, &eval.EvalOptions{
		Capabilities: map[string]bool{"net:ping": true}, EffectStub: stub,
	}); err == nil {
		t.Fatal("expected ErrBoundsViolation on MaxRequestBytes")
	} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrBoundsViolation {
		t.Fatalf("want ErrBoundsViolation, got %s", code)
	}
}

func TestP1SetQueueBytesCastAndCheckpoints(t *testing.T) {
	sp := testSpan("extra.fari", 1, 1)
	prog := ir.NewProgram("extra_ops")
	setT := ir.TSet(ir.TInt64(), 4)
	setT8 := ir.TSet(ir.TInt64(), 8)
	qT := ir.TQueue(ir.TInt64(), 4)
	resI8 := ir.TResult(ir.TInt8(), ir.TUtf8(0, 64))

	prog.Functions = []ir.FuncDecl{
		{
			// Set union + intersect + diff + sorted items.
			Name: "set_ops", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: setT, Span: sp}, {Name: "b", Type: setT, Span: sp}},
			Return: ir.TTuple(ir.TSeq(ir.TInt64(), 0, 8), ir.TSeq(ir.TInt64(), 0, 4), ir.TSeq(ir.TInt64(), 0, 4)),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetItems, Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetUnion, Target: ir.EVar("a", setT, sp), Args: []*ir.Expr{ir.EVar("b", setT, sp)}, Type: setT8, Span: sp}, Span: sp},
					{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetItems, Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetIntersect, Target: ir.EVar("a", setT, sp), Args: []*ir.Expr{ir.EVar("b", setT, sp)}, Type: setT, Span: sp}, Span: sp},
					{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetItems, Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetDiff, Target: ir.EVar("a", setT, sp), Args: []*ir.Expr{ir.EVar("b", setT, sp)}, Type: setT, Span: sp}, Span: sp},
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			// Queue FIFO push/peek/pop.
			Name: "queue_fifo", Export: true,
			Return: ir.TTuple(ir.TOption(ir.TInt64()), ir.TOption(ir.TInt64())),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "q0", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueNew, Capacity: 4, Type: qT, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q1", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q0", qT, sp), Args: []*ir.Expr{ir.EInt(10, ir.TInt64(), sp)}, Type: ir.TResult(qT, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q1u", Value: &ir.Expr{Kind: ir.ExprMatch, Target: ir.EVar("q1", ir.TResult(qT, ir.TUnit()), sp), Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: ir.EVar("v", qT, sp)}, {Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EVar("q0", qT, sp)}}, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q2", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q1u", qT, sp), Args: []*ir.Expr{ir.EInt(20, ir.TInt64(), sp)}, Type: ir.TResult(qT, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q2u", Value: &ir.Expr{Kind: ir.ExprMatch, Target: ir.EVar("q2", ir.TResult(qT, ir.TUnit()), sp), Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: ir.EVar("v", qT, sp)}, {Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EVar("q1u", qT, sp)}}, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "p1", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePop, Target: ir.EVar("q2u", qT, sp), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "p2", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePeek, Target: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("p1", ir.TTuple(ir.TOption(ir.TInt64()), qT), sp), Index: 1, Span: sp}, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						{Kind: ir.ExprTupleIndex, Target: ir.EVar("p1", ir.TTuple(ir.TOption(ir.TInt64()), qT), sp), Index: 0, Span: sp},
						ir.EVar("p2", ir.TOption(ir.TInt64()), sp),
					},
					Span: sp,
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			// Checked narrowing cast Int64 -> Result<Int8, Utf8>.
			Name: "narrow_i8", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return: resI8,
			Body:   &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("x", ir.TInt64(), sp), Type: resI8, Span: sp},
			Span:   sp,
		},
		{
			// Bytes hex encode & decode + StrFromBytes invalid UTF-8 rejection.
			Name: "hex_roundtrip", Export: true,
			Params: []ir.ParamDecl{{Name: "b", Type: ir.TBytes(0, 16), Span: sp}},
			Return: ir.TResult(ir.TBytes(0, 16), ir.TUnit()),
			Body: &ir.Expr{
				Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexDecode,
				Target: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexEncode, Target: ir.EVar("b", ir.TBytes(0, 16), sp), Type: ir.TUtf8(0, 32), Span: sp},
				Type:   ir.TResult(ir.TBytes(0, 16), ir.TUnit()),
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name: "utf8_from_bytes", Export: true,
			Params: []ir.ParamDecl{{Name: "b", Type: ir.TBytes(0, 16), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 16), ir.TUnit()),
			Body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrFromBytes,
				Target: ir.EVar("b", ir.TBytes(0, 16), sp),
				Type:   ir.TResult(ir.TUtf8(0, 16), ir.TUnit()),
				Span:   sp,
			},
			Span: sp,
		},
		{
			// Direct ExprCheckpoint + ExprRestore roundtrip.
			Name: "cp_expr_rt", Export: true,
			Effects: ir.NewEffectRow(string(ir.EffCheckpoint)),
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
			Body: &ir.Expr{
				Kind: ir.ExprRestore,
				Value: &ir.Expr{
					Kind:  ir.ExprCheckpoint,
					Value: ir.EVar("x", ir.TInt64(), sp),
					Type:  ir.TBytes(0, 4096),
					Span:  sp,
				},
				Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
				Span: sp,
			},
			Span: sp,
		},
	}

	sRes, err := eval.EvalFunc(prog, "set_ops", []eval.Value{
		eval.SetVal(4, eval.Int64Val(3), eval.Int64Val(1)),
		eval.SetVal(4, eval.Int64Val(2), eval.Int64Val(3)),
	}, nil)
	if err != nil {
		t.Fatalf("set_ops failed: %v", err)
	}
	u, inter, diff := sRes.Value.Elems[0].Elems, sRes.Value.Elems[1].Elems, sRes.Value.Elems[2].Elems
	if len(u) != 3 || u[0].IntVal != 1 || u[1].IntVal != 2 || u[2].IntVal != 3 ||
		len(inter) != 1 || inter[0].IntVal != 3 ||
		len(diff) != 1 || diff[0].IntVal != 1 {
		t.Fatalf("unexpected set results: union=%v inter=%v diff=%v", u, inter, diff)
	}

	qRes, err := eval.EvalFunc(prog, "queue_fifo", nil, nil)
	if err != nil || qRes.Value.Elems[0].Inner.IntVal != 10 || qRes.Value.Elems[1].Inner.IntVal != 20 {
		t.Fatalf("want queue (Some(10), Some(20)), got %v err=%v", qRes.Value, err)
	}

	cOk, err := eval.EvalFunc(prog, "narrow_i8", []eval.Value{eval.Int64Val(127)}, nil)
	if err != nil || !cOk.Value.IsOk || cOk.Value.Inner.IntVal != 127 {
		t.Fatalf("want Ok(127), got %v err=%v", cOk.Value, err)
	}
	cErr, err := eval.EvalFunc(prog, "narrow_i8", []eval.Value{eval.Int64Val(128)}, nil)
	if err != nil || cErr.Value.IsOk {
		t.Fatalf("want Err for Int64(128)->Int8, got %v err=%v", cErr.Value, err)
	}

	hRes, err := eval.EvalFunc(prog, "hex_roundtrip", []eval.Value{eval.BytesVal([]byte{0xde, 0xad, 0xbe, 0xef})}, nil)
	if err != nil || !hRes.Value.IsOk || len(hRes.Value.Inner.BytesVal) != 4 || hRes.Value.Inner.BytesVal[0] != 0xde {
		t.Fatalf("hex roundtrip failed: %v err=%v", hRes.Value, err)
	}
	badUTF8, err := eval.EvalFunc(prog, "utf8_from_bytes", []eval.Value{eval.BytesVal([]byte{0xff, 0xfe})}, nil)
	if err != nil || badUTF8.Value.IsOk {
		t.Fatalf("expected Result::Err on invalid UTF-8 bytes, got %v err=%v", badUTF8.Value, err)
	}

	cpRes, err := eval.EvalFunc(prog, "cp_expr_rt", []eval.Value{eval.Int64Val(999)}, nil)
	if err != nil || !cpRes.Value.IsOk || cpRes.Value.Inner.IntVal != 999 {
		t.Fatalf("want checkpoint/restore expr Ok(999), got %v err=%v", cpRes.Value, err)
	}
}

func TestP2AtomicityOnInterruptionAndRejectedClockIsolation(t *testing.T) {
	sp := testSpan("atom.fari", 1, 1)
	prog := ir.NewProgram("atom_sm")
	prog.Source = ir.NewSourceFile("atom.fari", []byte("fari 5\nexport application atom_sm\n"))
	prog.Effects = []ir.EffectDecl{
		{
			Name: "eff_ok", Kind: ir.EffExternal,
			RequestType: ir.TUtf8(0, 32), ResultType: ir.TUnit(),
			RequiredCapability: "cap:ok", MaxCalls: 4, MaxRequestBytes: 64, MaxResultBytes: 16, DeadlineMS: 1000,
			Retry: ir.RetryPolicy{MaxAttempts: 1}, Delivery: ir.DeliveryAtMostOnce, Span: sp,
		},
		{
			Name: "eff_denied", Kind: ir.EffExternal,
			RequestType: ir.TUtf8(0, 32), ResultType: ir.TUnit(),
			RequiredCapability: "cap:denied", MaxCalls: 4, MaxRequestBytes: 64, MaxResultBytes: 16, DeadlineMS: 1000,
			Retry: ir.RetryPolicy{MaxAttempts: 1}, Delivery: ir.DeliveryAtMostOnce, Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{Name: "init_fn", Export: true, Return: ir.TInt64(), Body: ir.EInt(0, ir.TInt64(), sp), Span: sp},
		{
			// Emits eff_ok, THEN tries eff_denied -> fails mid-step BEFORE state commit!
			Name: "step_fn", Export: true,
			Effects: ir.NewEffectRow("eff_ok", "eff_denied"),
			Params:  []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "eff_ok", Value: ir.EStr("first", 32, sp), Span: sp}, Span: sp},
					{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "eff_denied", Value: ir.EStr("second", 32, sp), Span: sp}, Span: sp},
				},
				Body: ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("x", ir.TInt64(), sp), ir.TInt64(), sp),
				Span: sp,
			},
			Span: sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_fn", StepFn: "step_fn",
		StateType: ir.TInt64(), EventType: ir.TInt64(),
		Budget: ir.BudgetSpec{MaxSteps: 1024, MaxCalls: 8, MaxPendingTickets: 8},
		Checkpoint: ir.CheckpointSchema{
			StateType: ir.TInt64(), PendingTicketsBound: 8, RequireExactPins: true, Span: sp,
		},
		Span: sp,
	}

	m, err := eval.Init(prog, eval.UnitVal(), &eval.MachineOptions{
		ClockMS:      500,
		Capabilities: map[string]bool{"cap:ok": true}, // cap:denied intentionally missing!
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Interruption BEFORE state commit: eff_ok emitted, then eff_denied refused -> atomic rollback!
	tr, _ := m.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 9999, Payload: eval.Int64Val(42)}, nil)
	if tr.Accepted || tr.Rejection == nil || tr.Rejection.Reason != eval.RejectUnauthorized {
		t.Fatalf("expected atomic refusal on 2nd unauthorized effect, got %+v", tr)
	}
	if m.State().IntVal != 0 {
		t.Fatalf("state mutated across failed step! got %d", m.State().IntVal)
	}
	if len(m.PendingTickets()) != 0 {
		t.Fatalf("leaked ticket from rolled-back step: %+v", m.PendingTickets())
	}
	if m.ClockMS() != 500 {
		t.Fatalf("rejected step must not advance clockMS! want 500, got %d", m.ClockMS())
	}

	// Non-monotonic event seq must also leave clock & state untouched!
	trBadSeq, _ := m.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventTick, TimestampMS: 8888}, nil)
	if trBadSeq.Accepted || trBadSeq.Rejection == nil || trBadSeq.Rejection.Reason != eval.RejectInvalidEvent || m.ClockMS() != 500 {
		t.Fatalf("non-monotonic event must reject without advancing clock, got %+v clock=%d", trBadSeq, m.ClockMS())
	}
}

func TestLimitsMergePartialAndOversizedOverridesAcrossEvalAndMachine(t *testing.T) {
	sp := testSpan("limits_merge.fari", 1, 1)

	// Program with hard profile ceilings: MaxAllocBytes=100, MaxLoopSteps=8, MaxCallDepth=2, MaxActors=1.
	prog := ir.NewProgram("limits_merge")
	prog.Source = ir.NewSourceFile("limits_merge.fari", []byte("fari 5\nexport application limits_merge\n"))
	prog.Profile.MaxAllocBytes = 100
	prog.Profile.MaxLoopSteps = 8
	prog.Profile.MaxCallDepth = 2
	prog.Profile.MaxActors = 1

	str96 := ir.TUtf8(0, 96)
	prog.Functions = []ir.FuncDecl{
		{
			Name: "echo", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: str96, Span: sp}},
			Return: str96,
			Body:   ir.EVar("s", str96, sp),
			Span:   sp,
		},
		{
			Name: "leaf_fn", Return: ir.TInt64(), Body: ir.EInt(1, ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "mid_fn", Return: ir.TInt64(), Body: ir.ECall("leaf_fn", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "deep_fn", Export: true, Return: ir.TInt64(), Body: ir.ECall("mid_fn", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "loop_8", Export: true,
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind:     ir.ExprRepeat,
				MaxIters: 8,
				Inits:    []ir.LetBinding{{Name: "i", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), sp), Span: sp}},
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtIf,
							Cond: ir.EBinary(ir.OpGe, ir.EVar("i", ir.TInt64(), sp), ir.EInt(7, ir.TInt64(), sp), ir.TBool(), sp),
							Then: []*ir.Stmt{
								{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("i", ir.TInt64(), sp), Span: sp}, Span: sp},
							},
							Span: sp,
						},
					},
					Body: &ir.Expr{Kind: ir.ExprContinue, Args: []*ir.Expr{ir.EBinary(ir.OpAdd, ir.EVar("i", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp)}, Span: sp},
					Span: sp,
				},
				Type: ir.TInt64(),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "init_sm", Export: true,
			Params: []ir.ParamDecl{{Name: "init_s", Type: str96, Span: sp}},
			Return: str96,
			Body:   ir.EVar("init_s", str96, sp),
			Span:   sp,
		},
		{
			Name: "step_sm", Export: true,
			Params: []ir.ParamDecl{
				{Name: "st", Type: str96, Span: sp},
				{Name: "ev", Type: str96, Span: sp},
			},
			Return: str96,
			Body:   ir.EVar("ev", str96, sp),
			Span:   sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn:    "init_sm",
		StepFn:    "step_sm",
		InputType: str96,
		StateType: str96,
		EventType: str96,
		Budget:    ir.BudgetSpec{MaxSteps: 8, MaxAllocBytes: 100, MaxPendingTickets: 4},
		Checkpoint: ir.CheckpointSchema{
			StateType:           str96,
			PendingTicketsBound: 4,
			EventType:           str96,
			RequireExactPins:    true,
			Span:                sp,
		},
		Span: sp,
	}
	prog.Actors = []ir.ActorDecl{
		{
			Name: "Worker", Export: true,
			StateType: str96, InitExpr: ir.EStr("ok", 96, sp),
			MessageType: str96, ReplyType: str96,
			MailboxLimit: 2, Backpressure: ir.BackpressureReject,
			Handlers: []ir.ActorHandler{{
				Name: "h", MessageName: "h", ParamName: "msg", ParamType: str96,
				Body: ir.EVar("msg", str96, sp), Span: sp,
			}},
			Budget: ir.BudgetSpec{MaxSteps: 8, MaxAllocBytes: 100},
			Span:   sp,
		},
	}

	// 96-byte string has ApproxBytes() = 16 + 96 = 112 > Profile.MaxAllocBytes (100),
	// yet passes type length validation against Utf8<0,96>.
	overInput := eval.StringVal("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	smallInput := eval.StringVal("0123456789abcdef01234567") // 24 bytes -> ApproxBytes = 40 (<=100, >32)

	partialStepsOnly := &eval.Limits{MaxSteps: 100}
	oversizedAll := &eval.Limits{
		MaxSteps:          1 << 20,
		MaxAllocBytes:     1 << 20,
		MaxCallDepth:      1 << 10,
		MaxOutputBytes:    1 << 20,
		MaxPendingTickets: 1 << 10,
		MaxActors:         1 << 10,
	}
	tighterAlloc := &eval.Limits{MaxAllocBytes: 32}

	t.Run("eval_func_partial_and_oversized_overrides", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			in   eval.Value
			lim  *eval.Limits
		}{
			{"baseline_nil", overInput, nil},
			{"partial_MaxSteps_100", overInput, partialStepsOnly},
			{"oversized_limits", overInput, oversizedAll},
			{"tighter_MaxAllocBytes_32", smallInput, tighterAlloc},
		} {
			res, err := eval.EvalFunc(prog, "echo", []eval.Value{tc.in}, &eval.EvalOptions{Limits: tc.lim})
			if err == nil {
				t.Fatalf("%s: expected ErrMemoryExceeded, got value %v", tc.name, res.Value)
			}
			if code, ok := eval.ErrCodeOf(err); !ok || code != eval.ErrMemoryExceeded {
				t.Fatalf("%s: want ErrMemoryExceeded, got %v (%v)", tc.name, code, err)
			}
			if res.Usage.Steps != 0 {
				t.Fatalf("%s: pre-eval rejection must consume 0 steps, got %d", tc.name, res.Usage.Steps)
			}
		}

		// Omitting MaxCallDepth or MaxSteps retains profile ceilings (MaxCallDepth=2, MaxLoopSteps=8).
		if _, err := eval.EvalFunc(prog, "deep_fn", nil, &eval.EvalOptions{Limits: partialStepsOnly}); err == nil {
			t.Fatal("expected ErrCallDepthExceeded with partial Limits{MaxSteps:100}")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrCallDepthExceeded {
			t.Fatalf("want ErrCallDepthExceeded, got %s", code)
		}
		if _, err := eval.EvalFunc(prog, "deep_fn", nil, &eval.EvalOptions{Limits: oversizedAll}); err == nil {
			t.Fatal("expected ErrCallDepthExceeded with oversized Limits")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrCallDepthExceeded {
			t.Fatalf("want ErrCallDepthExceeded, got %s", code)
		}
		if _, err := eval.EvalFunc(prog, "loop_8", nil, &eval.EvalOptions{Limits: oversizedAll}); err == nil {
			t.Fatal("expected ErrBudgetExceeded when Profile.MaxLoopSteps=8")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrBudgetExceeded {
			t.Fatalf("want ErrBudgetExceeded, got %s", code)
		}
	})

	t.Run("machine_init_step_restore_replay_partial_and_oversized_overrides", func(t *testing.T) {
		// Init rejects above-budget input under nil, partial, and oversized Limits.
		for _, tc := range []struct {
			name string
			lim  *eval.Limits
		}{
			{"init_nil", nil},
			{"init_partial_MaxSteps_100", partialStepsOnly},
			{"init_oversized", oversizedAll},
		} {
			if _, err := eval.Init(prog, overInput, &eval.MachineOptions{Limits: tc.lim}); err == nil {
				t.Fatalf("%s: expected ErrMemoryExceeded", tc.name)
			} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrMemoryExceeded {
				t.Fatalf("%s: want ErrMemoryExceeded, got %s (%v)", tc.name, code, err)
			}
		}

		// Step rejects above-budget EventInput under nil, partial, and oversized remainingBudget/MachineOptions.
		for _, tc := range []struct {
			name    string
			initLim *eval.Limits
			stepLim *eval.Limits
		}{
			{"step_nil_nil", nil, nil},
			{"step_partial_init_partial_step", partialStepsOnly, partialStepsOnly},
			{"step_oversized_init_oversized_step", oversizedAll, oversizedAll},
			{"step_nil_init_partial_step", nil, partialStepsOnly},
		} {
			m, err := eval.Init(prog, eval.StringVal("ok"), &eval.MachineOptions{Limits: tc.initLim})
			if err != nil {
				t.Fatalf("%s: Init failed: %v", tc.name, err)
			}
			initCP, err := m.Checkpoint()
			if err != nil {
				t.Fatalf("%s: Checkpoint failed: %v", tc.name, err)
			}

			overEv := eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 100, Payload: overInput}
			tr, err := m.Step(overEv, tc.stepLim)
			if err != nil {
				t.Fatalf("%s: Step unexpected err: %v", tc.name, err)
			}
			if tr.Accepted || tr.Rejection == nil || tr.Rejection.Code != eval.ErrMemoryExceeded || tr.BudgetUsed.Steps != 0 {
				t.Fatalf("%s: expected pre-eval ErrMemoryExceeded with 0 steps, got %+v", tc.name, tr)
			}
			if m.State().StrVal != "ok" {
				t.Fatalf("%s: state mutated on rejected step: %q", tc.name, m.State().StrVal)
			}

			// Replay with the same partial/oversized Limits must reproduce the exact rejection offline.
			trace, _, err := eval.Replay(prog, initCP, []eval.AdmittedEvent{overEv}, &eval.ReplayOptions{Limits: tc.stepLim})
			if err != nil {
				t.Fatalf("%s: Replay failed: %v", tc.name, err)
			}
			if len(trace.Entries) != 1 || trace.Entries[0].Transition.Accepted || trace.Entries[0].Transition.Rejection.Code != eval.ErrMemoryExceeded {
				t.Fatalf("%s: Replay did not enforce merged MaxAllocBytes: %+v", tc.name, trace.Entries)
			}
		}

		// Restore also enforces tightened Limits against checkpointed state.
		m, err := eval.Init(prog, eval.StringVal("0123456789"), nil)
		if err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		cp, err := m.Checkpoint()
		if err != nil {
			t.Fatalf("Checkpoint failed: %v", err)
		}
		if _, err := eval.Restore(prog, cp, &eval.MachineOptions{Limits: &eval.Limits{MaxAllocBytes: 8}}); err == nil {
			t.Fatal("expected Restore ErrMemoryExceeded when tightened MaxAllocBytes < state bytes")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrMemoryExceeded {
			t.Fatalf("want ErrMemoryExceeded on Restore, got %s", code)
		}
	})

	t.Run("actor_system_partial_and_oversized_overrides", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			lim  *eval.Limits
		}{
			{"actor_partial", partialStepsOnly},
			{"actor_oversized", oversizedAll},
		} {
			as, err := eval.NewActorSystem(prog, &eval.ActorSystemOptions{Limits: tc.lim})
			if err != nil {
				t.Fatalf("%s: NewActorSystem failed: %v", tc.name, err)
			}
			ref1, err := as.Spawn("Worker", nil, nil)
			if err != nil {
				t.Fatalf("%s: Spawn 1 failed: %v", tc.name, err)
			}
			if _, err := as.Spawn("Worker", nil, nil); err == nil {
				t.Fatalf("%s: expected ErrActorLimitExceeded on 2nd actor when MaxActors=1", tc.name)
			} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrActorLimitExceeded {
				t.Fatalf("%s: want ErrActorLimitExceeded, got %s", tc.name, code)
			}
			if err := as.Send("caller", ref1, "h", overInput); err == nil {
				t.Fatalf("%s: expected ErrMemoryExceeded on oversized Send", tc.name)
			} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrMemoryExceeded {
				t.Fatalf("%s: want ErrMemoryExceeded on Send, got %s", tc.name, code)
			}
		}
	})
}
