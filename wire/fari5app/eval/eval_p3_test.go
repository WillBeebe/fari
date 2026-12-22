package eval_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildP3SupervisorProgram(strategy ir.SupervisionStrategy, maxRestarts, windowMS uint64) *ir.Program {
	sp := testSpan("actors.fari", 1, 1)
	prog := ir.NewProgram("p3_actors")
	prog.Source = ir.NewSourceFile("actors.fari", []byte("fari 5\nexport application p3_actors\n"))

	// Worker actor: state=Int64 (accumulated work), msg=Int64 (if < 0 -> triggers overflow/Err failure!), reply=Int64.
	workerHandler := ir.ActorHandler{
		Name:        "work",
		MessageName: "work",
		ParamName:   "n",
		ParamType:   ir.TInt64(),
		Body: &ir.Expr{
			Kind: ir.ExprIf,
			Cond: ir.EBinary(ir.OpLt, ir.EVar("n", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
			// Negative input triggers explicit actor failure via Result::Err.
			Then: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("crash_negative", 32, sp), Type: ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64()), ir.TUtf8(0, 32)), Span: sp},
			Else: &ir.Expr{
				Kind: ir.ExprResultOk,
				Value: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
						ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
					},
					Span: sp,
				},
				Type: ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64()), ir.TUtf8(0, 32)),
				Span: sp,
			},
			Span: sp,
		},
		Span: sp,
	}

	prog.Actors = []ir.ActorDecl{
		{
			Name:            "Worker",
			Export:          true,
			StateType:       ir.TInt64(),
			InitExpr:        ir.EInt(0, ir.TInt64(), sp),
			MessageType:     ir.TInt64(),
			ReplyType:       ir.TInt64(),
			MailboxLimit:    2,
			Backpressure:    ir.BackpressureReject,
			PerSenderOrder:  true,
			RestartEpochPin: true,
			Handlers:        []ir.ActorHandler{workerHandler},
			Budget:          ir.BudgetSpec{MaxSteps: 2048},
			Span:            sp,
		},
		{
			Name:            "DropWorker",
			Export:          true,
			StateType:       ir.TInt64(),
			InitExpr:        ir.EInt(0, ir.TInt64(), sp),
			MessageType:     ir.TInt64(),
			ReplyType:       ir.TInt64(),
			MailboxLimit:    1,
			Backpressure:    ir.BackpressureDropNewest,
			PerSenderOrder:  true,
			RestartEpochPin: true,
			Handlers:        []ir.ActorHandler{workerHandler},
			Budget:          ir.BudgetSpec{MaxSteps: 2048},
			Span:            sp,
		},
	}

	prog.Supervisors = []ir.SupervisorSpec{
		{
			Name:                    "PoolSup",
			Export:                  true,
			Strategy:                strategy,
			MaxRestarts:             maxRestarts,
			WindowMS:                windowMS,
			EpochIncrementOnRestart: true,
			OnExhausted:             "fail",
			Children: []ir.SupervisedChildSpec{
				{Name: "w1", Actor: "Worker", Restart: ir.RestartPermanent, BudgetShare: ir.BudgetSpec{MaxSteps: 1024}, ShutdownDeadlineMS: 1000, Span: sp},
				{Name: "w2", Actor: "Worker", Restart: ir.RestartTransient, BudgetShare: ir.BudgetSpec{MaxSteps: 1024}, ShutdownDeadlineMS: 1000, Span: sp},
				{Name: "w3", Actor: "Worker", Restart: ir.RestartTemporary, BudgetShare: ir.BudgetSpec{MaxSteps: 1024}, ShutdownDeadlineMS: 1000, Span: sp},
			},
			Span: sp,
		},
	}
	return prog
}

func TestP3SupervisionEpochPinningAndZeroOrphans(t *testing.T) {
	t.Run("one_for_one_restart_increments_epoch_and_rejects_stale_ref", func(t *testing.T) {
		prog := buildP3SupervisorProgram(ir.SuperviseOneForOne, 2, 1000)
		as, err := eval.NewActorSystem(prog, &eval.ActorSystemOptions{ClockMS: 100})
		if err != nil {
			t.Fatalf("NewActorSystem failed: %v", err)
		}
		sup, err := as.StartSupervisor("PoolSup")
		if err != nil {
			t.Fatalf("StartSupervisor failed: %v", err)
		}
		w1OldRef, _ := as.SupervisorChildRef("PoolSup", "w1")
		w2Ref, _ := as.SupervisorChildRef("PoolSup", "w2")

		// Normal ask on w1 succeeds (state 0 -> 10).
		rep, err := as.Ask("caller", w1OldRef, "work", eval.Int64Val(10), 1000)
		if err != nil || rep.IntVal != 10 {
			t.Fatalf("want reply 10, got %v err=%v", rep, err)
		}

		// Negative payload crashes w1 -> PoolSup restarts ONLY w1 (one_for_one), bumping w1 epoch 1 -> 2!
		if _, err := as.Ask("caller", w1OldRef, "work", eval.Int64Val(-1), 1000); err == nil {
			t.Fatal("expected worker crash error on negative input")
		}
		w1NewRef, _ := as.SupervisorChildRef("PoolSup", "w1")
		w2AfterRef, _ := as.SupervisorChildRef("PoolSup", "w2")
		if w1NewRef.Epoch != 2 {
			t.Fatalf("expected w1 epoch incremented to 2, got %d", w1NewRef.Epoch)
		}
		if w2AfterRef.Epoch != 1 || w2Ref.Epoch != 1 {
			t.Fatalf("one_for_one must not restart w2, got epoch %d", w2AfterRef.Epoch)
		}

		// Stale epoch-1 ActorRef MUST be rejected with ErrStaleEpoch!
		if err := as.Send("caller", w1OldRef, "work", eval.Int64Val(5)); err == nil {
			t.Fatal("expected ErrStaleEpoch on old ActorRef Send")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrStaleEpoch {
			t.Fatalf("want ErrStaleEpoch, got %s", code)
		}

		// Fresh epoch-2 ref works cleanly from reset state (0 + 7 = 7)!
		rep2, err := as.Ask("caller", w1NewRef, "work", eval.Int64Val(7), 1000)
		if err != nil || rep2.IntVal != 7 {
			t.Fatalf("want fresh state reply 7, got %v err=%v", rep2, err)
		}

		// 2nd restart within window succeeds (MaxRestarts=2), 3rd exhausts supervisor & stops ALL children cleanly!
		_, _ = as.Ask("caller", w1NewRef, "work", eval.Int64Val(-1), 1000)
		w1Epoch3, _ := as.SupervisorChildRef("PoolSup", "w1")
		if w1Epoch3.Epoch != 3 {
			t.Fatalf("expected w1 epoch 3, got %d", w1Epoch3.Epoch)
		}
		_, _ = as.Ask("caller", w1Epoch3, "work", eval.Int64Val(-1), 1000)
		if !sup.Exhausted {
			t.Fatal("expected supervisor to be exhausted on 3rd restart within WindowMS")
		}
		orphActors, orphTkts := as.OrphanCheck()
		if len(orphActors) != 0 || len(orphTkts) != 0 {
			t.Fatalf("expected zero orphans after exhaustion, got actors=%v tickets=%v", orphActors, orphTkts)
		}
	})

	t.Run("rest_for_one_and_one_for_all_strategies", func(t *testing.T) {
		// rest_for_one: failing w2 restarts w2 (transient) and stops w3 (temporary), leaves w1 untouched.
		pRest := buildP3SupervisorProgram(ir.SuperviseRestForOne, 3, 5000)
		as1, _ := eval.NewActorSystem(pRest, nil)
		_, _ = as1.StartSupervisor("PoolSup")
		w2, _ := as1.SupervisorChildRef("PoolSup", "w2")
		act, err := as1.FailActor(w2.ActorID, true, "boom")
		if err != nil {
			t.Fatalf("FailActor rest_for_one failed: %v", err)
		}
		w1After, _ := as1.SupervisorChildRef("PoolSup", "w1")
		w2After, _ := as1.SupervisorChildRef("PoolSup", "w2")
		w3Ref, _ := as1.SupervisorChildRef("PoolSup", "w3")
		w3Inst, _ := as1.Actor(w3Ref.ActorID)
		if w1After.Epoch != 1 || w2After.Epoch != 2 || w3Inst.Alive {
			t.Fatalf("rest_for_one mismatch: w1.epoch=%d w2.epoch=%d w3.alive=%v act=%+v", w1After.Epoch, w2After.Epoch, w3Inst.Alive, act)
		}

		// one_for_all: failing w2 restarts BOTH w1 and w2!
		pAll := buildP3SupervisorProgram(ir.SuperviseOneForAll, 3, 5000)
		as2, _ := eval.NewActorSystem(pAll, nil)
		_, _ = as2.StartSupervisor("PoolSup")
		w2b, _ := as2.SupervisorChildRef("PoolSup", "w2")
		if _, err := as2.FailActor(w2b.ActorID, true, "boom_all"); err != nil {
			t.Fatalf("FailActor one_for_all failed: %v", err)
		}
		w1b, _ := as2.SupervisorChildRef("PoolSup", "w1")
		w2bAfter, _ := as2.SupervisorChildRef("PoolSup", "w2")
		if w1b.Epoch != 2 || w2bAfter.Epoch != 2 {
			t.Fatalf("one_for_all must restart w1 & w2, got epochs w1=%d w2=%d", w1b.Epoch, w2bAfter.Epoch)
		}
	})

	t.Run("mailbox_backpressure_and_per_sender_fifo", func(t *testing.T) {
		prog := buildP3SupervisorProgram(ir.SuperviseOneForOne, 2, 1000)
		as, _ := eval.NewActorSystem(prog, nil)
		wRef, _ := as.Spawn("Worker", nil, nil)
		// MailboxLimit=2 with BackpressureReject: 2 sends succeed, 3rd rejects!
		if err := as.Send("s1", wRef, "work", eval.Int64Val(1)); err != nil {
			t.Fatalf("send 1 failed: %v", err)
		}
		if err := as.Send("s1", wRef, "work", eval.Int64Val(2)); err != nil {
			t.Fatalf("send 2 failed: %v", err)
		}
		if err := as.Send("s1", wRef, "work", eval.Int64Val(3)); err == nil {
			t.Fatal("expected ErrActorBackpressure on 3rd send")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrActorBackpressure {
			t.Fatalf("want ErrActorBackpressure, got %s", code)
		}
		// FIFO order: 0+1=1, then 1+2=3.
		r1, _ := as.ProcessNext(wRef.ActorID)
		r2, _ := as.ProcessNext(wRef.ActorID)
		if r1.Reply.IntVal != 1 || r2.Reply.IntVal != 3 {
			t.Fatalf("expected FIFO replies 1 then 3, got %d then %d", r1.Reply.IntVal, r2.Reply.IntVal)
		}

		// DropNewest drops silently when full.
		dRef, _ := as.Spawn("DropWorker", nil, nil)
		if err := as.Send("s1", dRef, "work", eval.Int64Val(5)); err != nil {
			t.Fatalf("drop worker send 1 failed: %v", err)
		}
		if err := as.Send("s1", dRef, "work", eval.Int64Val(99)); err != nil {
			t.Fatalf("drop_newest must not return error on full mailbox, got %v", err)
		}
		dr1, _ := as.ProcessNext(dRef.ActorID)
		dr2, _ := as.ProcessNext(dRef.ActorID)
		if dr1.Reply.IntVal != 5 || dr2.Processed {
			t.Fatalf("expected only first message processed, got dr1=%+v dr2=%+v", dr1, dr2)
		}
	})
}

func TestP3QuorumRaceJoinSelectDeadlineRetryCancelAndCompensation(t *testing.T) {
	sp := testSpan("orch.fari", 1, 1)

	t.Run("three_worker_quorum_2_of_3_with_late_third_answer", func(t *testing.T) {
		prog := ir.NewProgram("quorum_prog")
		prog.Functions = []ir.FuncDecl{
			{
				Name:    "fanout_quorum",
				Export:  true,
				Effects: ir.NewEffectRow(string(ir.EffAwait)),
				Return:  ir.TSeq(ir.TUtf8(0, 32), 2, 3),
				Body: &ir.Expr{
					Kind:       ir.ExprQuorum,
					Quorum:     2,
					LatePolicy: "cancel",
					Branches: []ir.ConcurrentBranch{
						{Name: "w1", Expr: ir.EStr("ans-w1", 32, sp), Span: sp},
						{Name: "w2", Expr: ir.EStr("ans-w2", 32, sp), Span: sp},
						{Name: "w3", Expr: ir.EStr("ans-w3", 32, sp), Span: sp},
					},
					Type: ir.TSeq(ir.TUtf8(0, 32), 2, 3),
					Span: sp,
				},
				Span: sp,
			},
			{
				Name:    "race_branches",
				Export:  true,
				Effects: ir.NewEffectRow(string(ir.EffAwait)),
				Return:  ir.TUtf8(0, 32),
				Body: &ir.Expr{
					Kind: ir.ExprRace,
					Branches: []ir.ConcurrentBranch{
						{Name: "slow", Expr: ir.EStr("slow-val", 32, sp), Span: sp},
						{Name: "fast", Expr: ir.EStr("fast-val", 32, sp), Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
			{
				Name:    "join_branches",
				Export:  true,
				Effects: ir.NewEffectRow(string(ir.EffAwait)),
				Return:  ir.TTuple(ir.TInt64(), ir.TUtf8(0, 16)),
				Body: &ir.Expr{
					Kind: ir.ExprJoin,
					Branches: []ir.ConcurrentBranch{
						{Name: "a", Expr: ir.EInt(7, ir.TInt64(), sp), Span: sp},
						{Name: "b", Expr: ir.EStr("ok", 16, sp), Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
		}

		// Schedule w2 at t=10ms, w1 at t=25ms, late w3 at t=90ms!
		sched := &eval.OrchestrationSchedule{
			BranchArrivals: map[string]eval.ScheduledOutcome{
				"w1":   {ArrivalMS: 25},
				"w2":   {ArrivalMS: 10},
				"w3":   {ArrivalMS: 90},
				"slow": {ArrivalMS: 50},
				"fast": {ArrivalMS: 12},
			},
		}
		qRes, err := eval.EvalFunc(prog, "fanout_quorum", nil, &eval.EvalOptions{Schedule: sched})
		if err != nil {
			t.Fatalf("fanout_quorum failed: %v", err)
		}
		if len(qRes.Value.Elems) != 2 || qRes.Value.Elems[0].StrVal != "ans-w2" || qRes.Value.Elems[1].StrVal != "ans-w1" {
			t.Fatalf("expected observed arrival quorum [ans-w2, ans-w1], got %v", qRes.Value)
		}
		sawLateCancel := false
		for _, ev := range qRes.Events {
			if ev.Kind == "branch_cancelled" && ev.Branch == "w3" {
				sawLateCancel = true
			}
		}
		if !sawLateCancel {
			t.Fatalf("expected late branch w3 to be cancelled after quorum reached; events=%+v", qRes.Events)
		}

		// Quorum fails when 2 of 3 fail!
		failSched := &eval.OrchestrationSchedule{
			BranchArrivals: map[string]eval.ScheduledOutcome{
				"w1": {ArrivalMS: 10, FailErr: "timeout"},
				"w2": {ArrivalMS: 15, FailErr: "capacity_exhausted"},
				"w3": {ArrivalMS: 20},
			},
		}
		if _, err := eval.EvalFunc(prog, "fanout_quorum", nil, &eval.EvalOptions{Schedule: failSched}); err == nil {
			t.Fatal("expected ErrQuorumFailed when only 1 of 3 succeeds")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrQuorumFailed {
			t.Fatalf("want ErrQuorumFailed, got %s", code)
		}

		// Race selects fast winner & cancels slow loser!
		rRes, err := eval.EvalFunc(prog, "race_branches", nil, &eval.EvalOptions{Schedule: sched})
		if err != nil || rRes.Value.StrVal != "fast-val" {
			t.Fatalf("want race winner fast-val, got %v err=%v", rRes.Value, err)
		}

		// Join gathers all branches into tuple!
		jRes, err := eval.EvalFunc(prog, "join_branches", nil, nil)
		if err != nil || jRes.Value.Elems[0].IntVal != 7 || jRes.Value.Elems[1].StrVal != "ok" {
			t.Fatalf("want join (7, ok), got %v err=%v", jRes.Value, err)
		}
	})

	t.Run("select_deadline_retry_and_lifo_compensation", func(t *testing.T) {
		prog := ir.NewProgram("p3_full")
		prog.Effects = []ir.EffectDecl{
			{
				Name: "flaky_op", Kind: ir.EffExternal,
				RequestType: ir.TUtf8(0, 32), ResultType: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)),
				RequiredCapability: "op:run", MaxCalls: 10, MaxRequestBytes: 64, MaxResultBytes: 64, DeadlineMS: 5000,
				Retry:    ir.RetryPolicy{MaxAttempts: 3, InitialBackoffMS: 10, MaxBackoffMS: 100, Backoff: ir.BackoffExponential, IdempotentOnly: true},
				Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
			},
			{
				Name: "undo_a", Kind: ir.EffCompensate,
				RequestType: ir.TUtf8(0, 32), ResultType: ir.TUnit(),
				RequiredCapability: "comp:a", MaxCalls: 4, MaxRequestBytes: 64, MaxResultBytes: 16, DeadlineMS: 5000,
				Retry: ir.RetryPolicy{MaxAttempts: 1}, Delivery: ir.DeliveryAtMostOnce, Span: sp,
			},
			{
				Name: "undo_b", Kind: ir.EffCompensate,
				RequestType: ir.TUtf8(0, 32), ResultType: ir.TUnit(),
				RequiredCapability: "comp:b", MaxCalls: 4, MaxRequestBytes: 64, MaxResultBytes: 16, DeadlineMS: 5000,
				Retry: ir.RetryPolicy{MaxAttempts: 1}, Delivery: ir.DeliveryAtMostOnce, Span: sp,
			},
		}
		prog.Functions = []ir.FuncDecl{
			{
				// Retry with exponential backoff: fails twice ("transient"), succeeds on attempt 3!
				Name: "retry_op", Export: true,
				Effects: ir.NewEffectRow("flaky_op"),
				Return:  ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)),
				Body: &ir.Expr{
					Kind: ir.ExprRetry,
					RetryPolicy: &ir.RetryPolicy{
						MaxAttempts: 3, InitialBackoffMS: 10, MaxBackoffMS: 50,
						Backoff: ir.BackoffExponential, IdempotentOnly: true,
						RetryableErrors: []string{"transient"},
					},
					Body: &ir.Expr{
						Kind: ir.ExprPerform, Effect: "flaky_op", Value: ir.EStr("req", 32, sp), Span: sp,
					},
					Span: sp,
				},
				Span: sp,
			},
			{
				// Deadline triggers Else fallback when branch arrival exceeds virtual-clock budget!
				Name: "deadline_timeout", Export: true,
				Effects: ir.NewEffectRow(string(ir.EffClock), string(ir.EffAwait)),
				Return:  ir.TUtf8(0, 32),
				Body: &ir.Expr{
					Kind:  ir.ExprDeadline,
					Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 20, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp},
					Body: &ir.Expr{
						Kind: ir.ExprRace,
						Branches: []ir.ConcurrentBranch{
							{Name: "too_slow", Expr: ir.EStr("done", 32, sp), Span: sp},
						},
						Span: sp,
					},
					Else: ir.EStr("timed_out", 32, sp),
					Span: sp,
				},
				Span: sp,
			},
			{
				// LIFO compensation: register undo_a, then undo_b, then return Result::Err -> runs undo_b then undo_a!
				Name: "saga_fail_lifo", Export: true,
				Effects: ir.NewEffectRow(string(ir.EffCompensate)),
				Return:  ir.TResult(ir.TUnit(), ir.TUtf8(0, 32)),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtDeferCompensate, Compensator: "undo_a", Value: ir.EStr("stepA", 32, sp), Span: sp},
						{Kind: ir.StmtDeferCompensate, Compensator: "undo_b", Value: ir.EStr("stepB", 32, sp), Span: sp},
					},
					Body: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("stepC_failed", 32, sp), Type: ir.TResult(ir.TUnit(), ir.TUtf8(0, 32)), Span: sp},
					Span: sp,
				},
				Span: sp,
			},
			{
				// Select across two bounded channels: picks ready channel ch2 and binds value!
				Name: "select_ch", Export: true,
				Effects: ir.NewEffectRow(string(ir.EffAwait)),
				Params: []ir.ParamDecl{
					{Name: "ch1", Type: ir.TChannel(ir.TInt64(), 4), Span: sp},
					{Name: "ch2", Type: ir.TChannel(ir.TInt64(), 4), Span: sp},
				},
				Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprSelect,
					SelectArms: []ir.SelectArm{
						{Name: "arm1", Source: ir.EVar("ch1", ir.TChannel(ir.TInt64(), 4), sp), BindVar: "x", Body: ir.EVar("x", ir.TInt64(), sp), Span: sp},
						{Name: "arm2", Source: ir.EVar("ch2", ir.TChannel(ir.TInt64(), 4), sp), BindVar: "y", Body: ir.EBinary(ir.OpAdd, ir.EVar("y", ir.TInt64(), sp), ir.EInt(100, ir.TInt64(), sp), ir.TInt64(), sp), Span: sp},
					},
					Else: ir.EInt(-1, ir.TInt64(), sp),
					Span: sp,
				},
				Span: sp,
			},
		}

		// 1. Retry succeeds on attempt 3 with exponential backoff (10ms + 20ms).
		calls := 0
		retryRes, err := eval.EvalFunc(prog, "retry_op", nil, &eval.EvalOptions{
			Capabilities: map[string]bool{"op:run": true},
			EffectStub: func(req eval.EffectRequest) (eval.Value, error) {
				calls++
				if calls < 3 {
					return eval.ResultErr(eval.StringVal("transient")), nil
				}
				return eval.ResultOk(eval.Int64Val(777)), nil
			},
		})
		if err != nil || !retryRes.Value.IsOk || retryRes.Value.Inner.IntVal != 777 || calls != 3 {
			t.Fatalf("want Ok(777) after 3 attempts, got %v calls=%d err=%v", retryRes.Value, calls, err)
		}

		// 2. Deadline timeout takes Else branch!
		dlRes, err := eval.EvalFunc(prog, "deadline_timeout", nil, &eval.EvalOptions{
			ClockMS: 100,
			Schedule: &eval.OrchestrationSchedule{
				BranchArrivals: map[string]eval.ScheduledOutcome{"too_slow": {ArrivalMS: 150}},
			},
		})
		if err != nil || dlRes.Value.StrVal != "timed_out" {
			t.Fatalf("want timed_out, got %v err=%v", dlRes.Value, err)
		}

		// 3. LIFO Compensation runs undo_b (authorized) BEFORE undo_a (unauthorized -> blocked, not executed)!
		sagaRes, err := eval.EvalFunc(prog, "saga_fail_lifo", nil, &eval.EvalOptions{
			Capabilities: map[string]bool{"comp:b": true}, // intentionally omit comp:a to test separate auth!
		})
		if err != nil || sagaRes.Value.IsOk {
			t.Fatalf("want Result::Err, got %v err=%v", sagaRes.Value, err)
		}
		if len(sagaRes.Compensations) != 2 {
			t.Fatalf("expected 2 compensation records, got %+v", sagaRes.Compensations)
		}
		if sagaRes.Compensations[0].Compensator != "undo_b" || !sagaRes.Compensations[0].Authorized || !sagaRes.Compensations[0].Executed {
			t.Fatalf("expected first LIFO compensation undo_b authorized+executed, got %+v", sagaRes.Compensations[0])
		}
		if sagaRes.Compensations[1].Compensator != "undo_a" || sagaRes.Compensations[1].Authorized || sagaRes.Compensations[1].Executed {
			t.Fatalf("expected second LIFO compensation undo_a unauthorized+unexecuted, got %+v", sagaRes.Compensations[1])
		}

		// 4. Select picks ready channel ch2 and binds value!
		as, _ := eval.NewActorSystem(prog, nil)
		ch1 := as.CreateChannel("ch1", 4)
		ch2 := as.CreateChannel("ch2", 4)
		_ = as.SendChannel("ch2", eval.Int64Val(23))
		selRes, err := eval.EvalFunc(prog, "select_ch", []eval.Value{ch1, ch2}, &eval.EvalOptions{ActorSystem: as})
		if err != nil || selRes.Value.IntVal != 123 {
			t.Fatalf("want select result 123, got %v err=%v", selRes.Value, err)
		}
		// Empty channels hit Else branch (-1).
		selElse, err := eval.EvalFunc(prog, "select_ch", []eval.Value{ch1, ch2}, &eval.EvalOptions{ActorSystem: as})
		if err != nil || selElse.Value.IntVal != -1 {
			t.Fatalf("want select else -1, got %v err=%v", selElse.Value, err)
		}
	})
}
