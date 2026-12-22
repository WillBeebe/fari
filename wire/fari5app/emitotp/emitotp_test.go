package emitotp_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func beamTool(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("%s not found in PATH", name)
}

func sp(file string, line, col int) ir.Span {
	return ir.Span{File: file, Start: ir.Pos{Line: line, Col: col}, End: ir.Pos{Line: line, Col: col + 1}}
}

func baseAppProgram(mod string) *ir.Program {
	prog := ir.NewProgram(mod)
	prog.Source = ir.NewSourceFile(mod+".fari", []byte("// fari5app otp test fixture\nmodule "+mod+"\n"))

	// Types: Point record, Action choice, Node record inside bounded Arena.
	pointT := ir.TRecord("",
		ir.FieldDecl{Name: "x", Type: ir.TInt64()},
		ir.FieldDecl{Name: "y", Type: ir.TInt64()},
	)
	actionT := ir.TChoice("",
		ir.VariantDecl{Name: "Inc", Tag: 1, Fields: []ir.FieldDecl{{Name: "delta", Type: ir.TInt64()}}},
		ir.VariantDecl{Name: "Reset", Tag: 2},
	)
	nodeT := ir.TRecord("",
		ir.FieldDecl{Name: "val", Type: ir.TInt64()},
	)
	arenaT := ir.TArena("NodeArena", ir.TNamed("Node"), 8)
	refT := ir.TRef("NodeArena", ir.TNamed("Node"))
	resInt := ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))
	resArenaAlloc := ir.TResult(ir.TTuple(arenaT, refT), ir.TUnit())
	resArenaInt := ir.TResult(ir.TInt64(), ir.TUnit())

	prog.Types = []ir.TypeDecl{
		{Name: "Point", Export: true, Body: pointT, Span: sp(mod+".fari", 1, 1)},
		{Name: "Action", Export: true, Body: actionT, Span: sp(mod+".fari", 2, 1)},
		{Name: "Node", Export: true, Body: nodeT, Span: sp(mod+".fari", 3, 1)},
	}

	prog.Effects = []ir.EffectDecl{
		{
			Name:               "eval_step",
			Kind:               ir.EffPure,
			RequestType:        ir.TUnit(),
			ResultType:         ir.TUnit(),
			RequiredCapability: "eval",
			MaxCalls:           16,
			MaxRequestBytes:    64,
			MaxResultBytes:     64,
			DeadlineMS:         100,
			Delivery:           ir.DeliveryAtMostOnce,
			Idempotent:         true,
			CompensatingEffect: "rollback_item",
			Span:               sp(mod+".fari", 4, 1),
		},
		{
			Name:               "rollback_item",
			Kind:               ir.EffCompensate,
			RequestType:        ir.TInt64(),
			ResultType:         ir.TInt64(),
			RequiredCapability: "compensate",
			MaxCalls:           16,
			MaxRequestBytes:    64,
			MaxResultBytes:     64,
			DeadlineMS:         100,
			Delivery:           ir.DeliveryAtMostOnce,
			Idempotent:         true,
			Span:               sp(mod+".fari", 5, 1),
		},
	}

	// Compensator function used by ExprCompensate.
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name:    "undo_action",
		Export:  true,
		Params:  []ir.ParamDecl{{Name: "arg", Type: ir.TInt64()}},
		Return:  ir.TInt64(),
		Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body:    ir.EBinary(ir.OpSub, ir.EVar("arg", ir.TInt64(), ir.Span{}), ir.EInt(1, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{}),
		Span:    sp(mod+".fari", 6, 1),
	})

	// Helper Result-returning function to exercise Result and ? propagation.
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name:    "check_positive",
		Export:  true,
		Params:  []ir.ParamDecl{{Name: "n", Type: ir.TInt64()}},
		Return:  resInt,
		Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprIf,
			Type: resInt,
			Cond: ir.EBinary(ir.OpGt, ir.EVar("n", ir.TInt64(), ir.Span{}), ir.EInt(0, ir.TInt64(), ir.Span{}), ir.TBool(), ir.Span{}),
			Then: &ir.Expr{Kind: ir.ExprResultOk, Type: resInt, Value: ir.EVar("n", ir.TInt64(), ir.Span{})},
			Else: &ir.Expr{Kind: ir.ExprResultErr, Type: resInt, Value: ir.EStr("non_positive", 32, ir.Span{})},
		},
		Span: sp(mod+".fari", 7, 1),
	})

	// Bounded Fold with early FoldBreak + Match over Choice + Result propagation.
	seqInt8 := ir.TSeq(ir.TInt64(), 0, 8)
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name:       "decide_step",
		Export:     true,
		IsDecision: true,
		Params: []ir.ParamDecl{
			{Name: "act", Type: ir.TNamed("Action")},
			{Name: "xs", Type: seqInt8},
		},
		Return:  resInt,
		Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind:   ir.ExprMatch,
			Type:   resInt,
			Target: ir.EVar("act", ir.TNamed("Action"), ir.Span{}),
			Arms: []ir.MatchArm{
				{
					Pattern: &ir.Pattern{
						Kind:     ir.PatChoice,
						TypeName: "Action",
						Name:     "Inc",
						Fields:   []ir.FieldPattern{{Name: "delta", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "delta"}}},
					},
					Body: &ir.Expr{
						Kind: ir.ExprBlock,
						Type: resInt,
						Stmts: []*ir.Stmt{
							{
								Kind: ir.StmtLet,
								Name: "checked",
								Value: &ir.Expr{
									Kind:  ir.ExprPropagate,
									Type:  ir.TInt64(),
									Value: ir.ECall("check_positive", resInt, ir.Span{}, ir.EVar("delta", ir.TInt64(), ir.Span{})),
								},
							},
						},
						Value: &ir.Expr{
							Kind: ir.ExprResultOk,
							Type: resInt,
							Value: &ir.Expr{
								Kind:     ir.ExprFold,
								Type:     ir.TInt64(),
								Target:   ir.EVar("xs", seqInt8, ir.Span{}),
								ElemVar:  "el",
								AccVar:   "acc",
								MaxSteps: 8,
								Init:     ir.EVar("checked", ir.TInt64(), ir.Span{}),
								Step: &ir.Expr{
									Kind: ir.ExprIf,
									Type: ir.TInt64(),
									Cond: ir.EBinary(ir.OpLt, ir.EVar("el", ir.TInt64(), ir.Span{}), ir.EInt(0, ir.TInt64(), ir.Span{}), ir.TBool(), ir.Span{}),
									Then: &ir.Expr{Kind: ir.ExprFoldBreak, Type: ir.TInt64(), Value: ir.EVar("acc", ir.TInt64(), ir.Span{})},
									Else: &ir.Expr{Kind: ir.ExprFoldContinue, Type: ir.TInt64(), Value: ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TInt64(), ir.Span{}), ir.EVar("el", ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
								},
							},
						},
					},
				},
				{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, TypeName: "Action", Name: "Reset"},
					Body:    &ir.Expr{Kind: ir.ExprResultOk, Type: resInt, Value: ir.EInt(0, ir.TInt64(), ir.Span{})},
				},
			},
		},
		Span: sp(mod+".fari", 8, 1),
	})

	// PQueue + Arena helper.
	pqT := ir.TPQueue(ir.TInt64(), nil, ir.OrderAsc, 8)
	pqT9 := ir.TPQueue(ir.TInt64(), nil, ir.OrderAsc, 9)
	pqT10 := ir.TPQueue(ir.TInt64(), nil, ir.OrderAsc, 10)
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name:    "arena_and_pqueue",
		Export:  true,
		Params:  []ir.ParamDecl{{Name: "seed", Type: ir.TInt64()}},
		Return:  resArenaInt,
		Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprBlock,
			Type: resArenaInt,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtLet, Name: "a0", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaNew, Type: arenaT, Capacity: 8}},
				{
					Kind: ir.StmtLet,
					Name: "nodev",
					Value: &ir.Expr{
						Kind:     ir.ExprRecord,
						Type:     ir.TNamed("Node"),
						TypeName: "Node",
						Fields:   []ir.FieldInit{{Name: "val", Value: ir.EVar("seed", ir.TInt64(), ir.Span{})}},
					},
				},
				{
					Kind: ir.StmtLet,
					Name: "alloc_pair",
					Value: &ir.Expr{
						Kind: ir.ExprPropagate,
						Type: ir.TTuple(arenaT, refT),
						Value: &ir.Expr{
							Kind:   ir.ExprCollectionOp,
							CollOp: ir.CollArenaAlloc,
							Type:   resArenaAlloc,
							Target: ir.EVar("a0", arenaT, ir.Span{}),
							Args:   []*ir.Expr{ir.EVar("nodev", ir.TNamed("Node"), ir.Span{})},
						},
					},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "a1",
					Value: &ir.Expr{Kind: ir.ExprTupleIndex, Type: arenaT, Target: ir.EVar("alloc_pair", ir.TTuple(arenaT, refT), ir.Span{}), Index: 0},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "ref0",
					Value: &ir.Expr{Kind: ir.ExprTupleIndex, Type: refT, Target: ir.EVar("alloc_pair", ir.TTuple(arenaT, refT), ir.Span{}), Index: 1},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "got_opt",
					Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaGet, Type: ir.TOption(ir.TNamed("Node")), Target: ir.EVar("a1", arenaT, ir.Span{}), Args: []*ir.Expr{ir.EVar("ref0", refT, ir.Span{})}},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "pq0",
					Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Type: pqT, Capacity: 8},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "pq1",
					Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Type: pqT9, Target: ir.EVar("pq0", pqT, ir.Span{}), Args: []*ir.Expr{ir.EInt(9, ir.TInt64(), ir.Span{})}},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "pq2",
					Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Type: pqT10, Target: ir.EVar("pq1", pqT9, ir.Span{}), Args: []*ir.Expr{ir.EInt(3, ir.TInt64(), ir.Span{})}},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "pop_pair",
					Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Type: ir.TTuple(ir.TOption(ir.TInt64()), pqT10), Target: ir.EVar("pq2", pqT10, ir.Span{})},
				},
				{
					Kind:  ir.StmtLet,
					Name:  "min_pq",
					Value: &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Type: ir.TInt64(), Target: &ir.Expr{Kind: ir.ExprTupleIndex, Type: ir.TOption(ir.TInt64()), Target: ir.EVar("pop_pair", ir.TTuple(ir.TOption(ir.TInt64()), pqT10), ir.Span{}), Index: 0}, Value: ir.EInt(0, ir.TInt64(), ir.Span{})},
				},
			},
			Value: &ir.Expr{
				Kind: ir.ExprResultOk,
				Type: resArenaInt,
				Value: ir.EBinary(
					ir.OpAdd,
					&ir.Expr{
						Kind: ir.ExprField,
						Type: ir.TInt64(),
						Target: &ir.Expr{
							Kind:   ir.ExprOptionUnwrapOr,
							Type:   ir.TNamed("Node"),
							Target: ir.EVar("got_opt", ir.TOption(ir.TNamed("Node")), ir.Span{}),
							Value:  &ir.Expr{Kind: ir.ExprRecord, Type: ir.TNamed("Node"), TypeName: "Node", Fields: []ir.FieldInit{{Name: "val", Value: ir.EInt(0, ir.TInt64(), ir.Span{})}}},
						},
						Field: "val",
					},
					ir.EVar("min_pq", ir.TInt64(), ir.Span{}),
					ir.TInt64(),
					ir.Span{},
				),
			},
		},
		Span: sp(mod+".fari", 9, 1),
	})

	// P3 concurrent orchestration showcase: Quorum (2-of-3), Race, Join, Deadline, Retry, Compensate.
	dur50 := &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 50, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS)}
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name:    "orchestrate_p3",
		Export:  true,
		Params:  []ir.ParamDecl{{Name: "base", Type: ir.TInt64()}},
		Return:  ir.TSeq(ir.TInt64(), 2, 3),
		Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock), string(ir.EffCompensate)),
		Body: &ir.Expr{
			Kind: ir.ExprBlock,
			Type: ir.TSeq(ir.TInt64(), 2, 3),
			Stmts: []*ir.Stmt{
				{
					Kind: ir.StmtLet,
					Name: "raced",
					Value: &ir.Expr{
						Kind: ir.ExprRace,
						Type: ir.TInt64(),
						Branches: []ir.ConcurrentBranch{
							{Name: "fast", Expr: ir.EBinary(ir.OpAdd, ir.EVar("base", ir.TInt64(), ir.Span{}), ir.EInt(1, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
							{Name: "slow", Expr: ir.EBinary(ir.OpAdd, ir.EVar("base", ir.TInt64(), ir.Span{}), ir.EInt(2, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
						},
					},
				},
				{
					Kind: ir.StmtLet,
					Name: "joined",
					Value: &ir.Expr{
						Kind: ir.ExprJoin,
						Type: ir.TTuple(ir.TInt64(), ir.TInt64()),
						Branches: []ir.ConcurrentBranch{
							{Name: "a", Expr: ir.EVar("raced", ir.TInt64(), ir.Span{})},
							{Name: "b", Expr: ir.EBinary(ir.OpAdd, ir.EVar("base", ir.TInt64(), ir.Span{}), ir.EInt(10, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
						},
					},
				},
				{
					Kind: ir.StmtLet,
					Name: "timed",
					Value: &ir.Expr{
						Kind:  ir.ExprDeadline,
						Type:  ir.TInt64(),
						Value: dur50,
						Body: &ir.Expr{
							Kind: ir.ExprRetry,
							Type: ir.TInt64(),
							RetryPolicy: &ir.RetryPolicy{
								MaxAttempts:      2,
								InitialBackoffMS: 1,
								MaxBackoffMS:     5,
								Backoff:          ir.BackoffFixed,
								IdempotentOnly:   true,
							},
							Body: &ir.Expr{
								Kind:        ir.ExprCompensate,
								Type:        ir.TInt64(),
								Compensator: "undo_action",
								CompArg:     ir.EVar("base", ir.TInt64(), ir.Span{}),
								Value:       &ir.Expr{Kind: ir.ExprTupleIndex, Type: ir.TInt64(), Target: ir.EVar("joined", ir.TTuple(ir.TInt64(), ir.TInt64()), ir.Span{}), Index: 1},
							},
						},
						Else: ir.EInt(0, ir.TInt64(), ir.Span{}),
					},
				},
			},
			Value: &ir.Expr{
				Kind:   ir.ExprQuorum,
				Type:   ir.TSeq(ir.TInt64(), 2, 3),
				Quorum: 2,
				Branches: []ir.ConcurrentBranch{
					{Name: "w1", Expr: ir.EVar("timed", ir.TInt64(), ir.Span{})},
					{Name: "w2", Expr: ir.EBinary(ir.OpAdd, ir.EVar("timed", ir.TInt64(), ir.Span{}), ir.EInt(1, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
					{Name: "w3", Expr: ir.EBinary(ir.OpAdd, ir.EVar("timed", ir.TInt64(), ir.Span{}), ir.EInt(2, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
				},
			},
		},
		Span: sp(mod+".fari", 10, 1),
	})

	// Guarded P3 Select function over ActorRef handles (copyable + admitted by erlang_otp).
	arInt := &ir.Type{Kind: ir.TypeActorRef, Name: "quorum_worker", Msg: ir.TNamed("Action"), Reply: ir.TInt64()}
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name:   "select_check",
		Export: true,
		Params: []ir.ParamDecl{
			{Name: "a1", Type: arInt},
			{Name: "a2", Type: arInt},
		},
		Return:  ir.TInt64(),
		Effects: ir.NewEffectRow(string(ir.EffAwait)),
		Body: &ir.Expr{
			Kind: ir.ExprSelect,
			Type: ir.TInt64(),
			SelectArms: []ir.SelectArm{
				{
					Name:    "first",
					Source:  ir.EVar("a1", arInt, ir.Span{}),
					BindVar: "x",
					Guard:   ir.EBinary(ir.OpGt, ir.EVar("x", ir.TInt64(), ir.Span{}), ir.EInt(10, ir.TInt64(), ir.Span{}), ir.TBool(), ir.Span{}),
					Body:    ir.EVar("x", ir.TInt64(), ir.Span{}),
				},
				{
					Name:    "fallback",
					Source:  ir.EVar("a2", arInt, ir.Span{}),
					BindVar: "y",
					Body:    ir.EBinary(ir.OpAdd, ir.EVar("y", ir.TInt64(), ir.Span{}), ir.EInt(100, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{}),
				},
			},
		},
		Span: sp(mod+".fari", 11, 1),
	})

	// P3 Actor + Supervisor.
	prog.Actors = []ir.ActorDecl{
		{
			Name:            "quorum_worker",
			Export:          true,
			StateType:       ir.TNamed("Point"),
			InitExpr:        &ir.Expr{Kind: ir.ExprRecord, Type: ir.TNamed("Point"), TypeName: "Point", Fields: []ir.FieldInit{{Name: "x", Value: ir.EInt(0, ir.TInt64(), ir.Span{})}, {Name: "y", Value: ir.EInt(0, ir.TInt64(), ir.Span{})}}},
			MessageType:     ir.TNamed("Action"),
			ReplyType:       ir.TInt64(),
			MailboxLimit:    4,
			Backpressure:    ir.BackpressureBlockFail,
			PerSenderOrder:  true,
			RestartEpochPin: true,
			Effects:         ir.NewEffectRow(string(ir.EffPure), string(ir.EffAwait), string(ir.EffClock), string(ir.EffCompensate)),
			Budget:          ir.BudgetSpec{MaxSteps: 8, MaxCalls: 8, MaxPendingTickets: 4},
			Handlers: []ir.ActorHandler{
				{
					Name:        "bump",
					MessageName: "Inc",
					ParamName:   "delta",
					ParamType:   ir.TInt64(),
					Effects:     ir.NewEffectRow(string(ir.EffPure)),
					Body: &ir.Expr{
						Kind:   ir.ExprRecordUpdate,
						Type:   ir.TNamed("Point"),
						Target: ir.EVar("state", ir.TNamed("Point"), ir.Span{}),
						Fields: []ir.FieldInit{
							{
								Name: "x",
								Value: ir.EBinary(
									ir.OpAdd,
									&ir.Expr{Kind: ir.ExprField, Type: ir.TInt64(), Target: ir.EVar("state", ir.TNamed("Point"), ir.Span{}), Field: "x"},
									ir.EVar("delta", ir.TInt64(), ir.Span{}),
									ir.TInt64(),
									ir.Span{},
								),
							},
						},
					},
					Span: sp(mod+".fari", 11, 1),
				},
				{
					Name:        "eval",
					MessageName: "Eval",
					ParamName:   "delta",
					ParamType:   ir.TInt64(),
					Effects:     ir.NewEffectRow(string(ir.EffPure)),
					Body: &ir.Expr{
						Kind: ir.ExprTuple,
						Type: ir.TTuple(ir.TNamed("Point"), ir.TInt64()),
						Args: []*ir.Expr{
							ir.EVar("state", ir.TNamed("Point"), ir.Span{}),
							ir.EVar("delta", ir.TInt64(), ir.Span{}),
						},
					},
					Span: sp(mod+".fari", 11, 20),
				},
			},
			Span: sp(mod+".fari", 12, 1),
		},
	}

	prog.Supervisors = []ir.SupervisorSpec{
		{
			Name:                    "worker_sup",
			Export:                  true,
			Strategy:                ir.SuperviseOneForOne,
			MaxRestarts:             2,
			WindowMS:                5000,
			EpochIncrementOnRestart: true,
			OnExhausted:             "escalate",
			Children: []ir.SupervisedChildSpec{
				{
					Name:               "actor",
					Actor:              "quorum_worker",
					Restart:            ir.RestartPermanent,
					BudgetShare:        ir.BudgetSpec{MaxSteps: 8, MaxCalls: 8, MaxPendingTickets: 4},
					ShutdownDeadlineMS: 2000,
					Span:               sp(mod+".fari", 13, 1),
				},
			},
			Span: sp(mod+".fari", 14, 1),
		},
	}
	return prog
}

func TestEmitAdmissionRejectionsAndModuleValidation(t *testing.T) {
	// 1. Float64 rejected at exact source span by caps.Admit(erlang_otp).
	f64T := ir.TFloat64(ir.DefaultFloat64Policy())
	pFloat := ir.NewProgram("float_bad")
	pFloat.Profile.AllowFloat64 = true
	pFloat.Functions = []ir.FuncDecl{
		{
			Name:    "bad_float",
			Params:  []ir.ParamDecl{{Name: "x", Type: f64T}},
			Return:  f64T,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body:    ir.EVar("x", f64T, sp("app.fari", 42, 7)),
			Span:    sp("app.fari", 41, 3),
		},
	}
	if _, err := emitotp.Emit(pFloat, emitotp.Options{Module: "float_bad"}); err == nil {
		t.Fatalf("expected erlang_otp to reject Float64, got nil")
	} else if !strings.Contains(err.Error(), "F5-TARGET") || !strings.Contains(err.Error(), "app.fari:41:3") {
		t.Fatalf("expected F5-TARGET with source span, got: %v", err)
	}

	// 2. HostHandle rejected at exact source span.
	pHost := ir.NewProgram("host_bad")
	pHost.Functions = []ir.FuncDecl{
		{
			Name:    "use_host",
			Params:  []ir.ParamDecl{{Name: "h", Type: ir.THostHandle("db")}},
			Return:  ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body:    ir.EInt(1, ir.TInt64(), sp("host.fari", 19, 5)),
			Span:    sp("host.fari", 18, 1),
		},
	}
	if _, err := emitotp.Emit(pHost, emitotp.Options{Module: "host_bad"}); err == nil {
		t.Fatalf("expected erlang_otp to reject HostHandle, got nil")
	} else if !strings.Contains(err.Error(), string(caps.TargetErlangOTP)) || !strings.Contains(err.Error(), "F5-TARGET") {
		t.Fatalf("expected F5-TARGET error, got: %v", err)
	}

	// 3. Invalid / reserved Erlang module names fail closed.
	good := baseAppProgram("good_mod")
	emptyProg := ir.NewProgram("")
	if _, err := emitotp.Emit(emptyProg, emitotp.Options{Module: ""}); err == nil {
		t.Fatalf("expected error when both opts.Module and prog.Module are empty")
	}
	for _, badMod := range []string{"BadMod", "123mod", "receive", "after"} {
		if _, err := emitotp.Emit(good, emitotp.Options{Module: badMod}); err == nil {
			t.Fatalf("expected error for invalid module name %q", badMod)
		}
	}
	if _, err := emitotp.Emit(nil, emitotp.Options{Module: "good_mod"}); err == nil {
		t.Fatalf("expected error for nil program")
	}
}

func TestEmitDeterministicDigests(t *testing.T) {
	prog := baseAppProgram("fari_det_app")
	out1, err := emitotp.Emit(prog, emitotp.Options{Module: "fari_det_app"})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	out2, err := emitotp.Emit(prog, emitotp.Options{Module: "fari_det_app"})
	if err != nil {
		t.Fatalf("second Emit failed: %v", err)
	}
	if !bytes.Equal(out1.Erlang, out2.Erlang) || !bytes.Equal(out1.Elixir, out2.Elixir) {
		t.Fatalf("non-deterministic emission between identical runs")
	}
	if out1.SourceDigest == "" || out1.InterfaceDigest == "" || out1.PlanDigest == "" {
		t.Fatalf("missing digest pins: %+v", out1)
	}
	if out1.Admission == nil || !out1.Admission.Admitted {
		t.Fatalf("expected admitted report, got %+v", out1.Admission)
	}
	if len(out1.Actors) != 1 || out1.Actors[0] != "quorum_worker" {
		t.Fatalf("unexpected actor list: %+v", out1.Actors)
	}
	if len(out1.Supervisors) != 1 || out1.Supervisors[0] != "worker_sup" {
		t.Fatalf("unexpected supervisor list: %+v", out1.Supervisors)
	}
}

func TestEmitOTPCompileAndLiveBEAMTrace(t *testing.T) {
	erlcBin, err := beamTool("erlc")
	if err != nil {
		t.Fatalf("erlc required for live BEAM verification: %v", err)
	}
	erlBin, err := beamTool("erl")
	if err != nil {
		t.Fatalf("erl required for live BEAM verification: %v", err)
	}

	prog := baseAppProgram("fari_otp_p3_test")
	out, err := emitotp.Emit(prog, emitotp.Options{
		Module:       "fari_otp_p3_test",
		ElixirModule: "Fari.App.TestP3",
	})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}

	progBnd := baseAppProgram("fari_otp_p3_bounded")
	progBnd.Profile.MaxPendingTickets = 3
	progBnd.Actors[0].Budget.MaxPendingTickets = 3
	outBnd, err := emitotp.Emit(progBnd, emitotp.Options{
		Module: "fari_otp_p3_bounded",
	})
	if err != nil {
		t.Fatalf("Emit bounded failed: %v", err)
	}

	tmpDir := t.TempDir()
	erlFile := filepath.Join(tmpDir, "fari_otp_p3_test.erl")
	supFile := filepath.Join(tmpDir, out.SupervisorModule+".erl")
	bndFile := filepath.Join(tmpDir, "fari_otp_p3_bounded.erl")
	exFile := filepath.Join(tmpDir, "fari_otp_p3_test_client.ex")
	driverFile := filepath.Join(tmpDir, "fari_p3_driver.erl")

	if err := os.WriteFile(erlFile, out.Erlang, 0o600); err != nil {
		t.Fatalf("write erl: %v", err)
	}
	if err := os.WriteFile(supFile, out.SupervisorErlang, 0o600); err != nil {
		t.Fatalf("write sup erl: %v", err)
	}
	if err := os.WriteFile(bndFile, outBnd.Erlang, 0o600); err != nil {
		t.Fatalf("write bnd erl: %v", err)
	}
	if err := os.WriteFile(exFile, out.Elixir, 0o600); err != nil {
		t.Fatalf("write ex: %v", err)
	}

	// Independent Erlang driver verifying EVERY P3 / OTP invariant step by step.
	driverSrc := `-module(fari_p3_driver).
-export([run/0]).

run() ->
    process_flag(trap_exit, true),
    M = fari_otp_p3_test,
    %% 1. Digest & pure function / collection / match / fold / arena / pqueue proofs
    SrcD = M:source_sha256(),
    true = is_binary(SrcD) andalso byte_size(SrcD) > 10,
    {ok, 16} = M:f_decide_step({'Inc', 5}, [1, 2, 8, -4, 99]),
    {ok, 0} = M:f_decide_step('Reset', [1, 2, 3]),
    {err, <<"non_positive">>} = M:f_decide_step({'Inc', 0}, [1, 2]),
    {ok, 15} = M:f_arena_and_pqueue(12),
    true = M:valid_Point(#{x => 1, y => 2}),
    false = M:valid_Point(#{x => <<"bad">>, y => 2}),
    P3Res = M:f_orchestrate_p3(5),
    true = length(P3Res) >= 2 andalso lists:all(fun(V) -> V >= 15 end, P3Res),
    {ok, Sel1} = M:start_link(1),
    {ok, Sel2} = M:start_link(1),
    SelRef1 = {actor_ref, Sel1, 1, quorum_worker},
    SelRef2 = {actor_ref, Sel2, 1, quorum_worker},
    {'EXIT', {{fari_select_error, invalid_source, 3}, _}} = (catch M:f_select_check(3, 7)),
    {reply, {ok, #{status := <<"accepted">>, reply_value := 3}}} = M:request(Sel1, #{op => submit, handler => 'Eval', payload => 3, notify_ready => true}, 5000),
    {reply, {ok, #{status := <<"accepted">>, reply_value := 7}}} = M:request(Sel2, #{op => submit, handler => 'Eval', payload => 7, notify_ready => true}, 5000),
    107 = M:f_select_check(SelRef1, SelRef2),
    {reply, {ok, #{status := <<"accepted">>, reply_value := 20}}} = M:request(Sel1, #{op => submit, handler => 'Eval', payload => 20, notify_ready => true}, 5000),
    {reply, {ok, #{status := <<"accepted">>, reply_value := 7}}} = M:request(Sel2, #{op => submit, handler => 'Eval', payload => 7, notify_ready => true}, 5000),
    20 = M:f_select_check(SelRef1, SelRef2),
    ok = M:stop(Sel1),
    ok = M:stop(Sel2),
    {ok, ExtSup} = fari_otp_p3_test_sup:start_link(10, #{mailbox_limit => 4}),
    [{actor, ExtPid}] = fari_otp_p3_test_sup:child_pids(ExtSup),
    {ok, #{epoch := 10}} = M:stats(ExtPid),
    exit(ExtSup, shutdown),
    receive {'EXIT', ExtSup, _} -> ok after 1000 -> ok end,
    io:format("TRACE step=1 pure_fn=ok arena_pqueue=15 decision_fold=16 p3_res=~p select=107,20 sup_mod=ok~n", [P3Res]),

    %% 2. Start supervisor with max_restarts=2, max_steps=32, mailbox_limit=3
    {ok, Sup} = M:start_supervisor(1, #{mailbox_limit => 3, backpressure => block_fail, max_steps => 32, max_restarts => 2, window_ms => 5000}),
    {ok, W1, 1} = M:worker(Sup),
    io:format("TRACE step=2 supervisor_started epoch=1 pid=~p~n", [W1]),

    %% 3. Per-sender strict sequence ordering (1 ok, dup 1 late, 3 out_of_order, 2 ok)
    {reply, {ok, #{status := <<"accepted">>, receipt := 1, revision := 1, epoch := 1, app_state := #{x := 4}}}} = M:submit(W1, sender_a, 1, {'Inc', 4}),
    {reply, {ok, #{status := <<"late">>, reason := <<"duplicate_seq">>, receipt := 1}}} = M:submit(W1, sender_a, 1, {'Inc', 9}),
    {reply, {ok, #{status := <<"late">>, reason := <<"out_of_order">>, receipt := 1}}} = M:submit(W1, sender_a, 3, {'Inc', 9}),
    {reply, {ok, #{status := <<"accepted">>, receipt := 2, revision := 2, app_state := #{x := 6}}}} = M:submit(W1, sender_a, 2, {'Inc', 2}),
    io:format("TRACE step=3 sender_order=ok receipt=2 revision=2 state_x=6~n"),

    %% 4. 3-worker 2-of-3 quorum + retired 3rd ticket + late 3rd reply rejected unchanged
    {reply, {ok, #{status := <<"rejected">>, reason := <<"invalid_quorum_bounds">>, receipt := 2}}} = M:quorum_dispatch(W1, 4, [worker_a, worker_b, worker_c]),
    {reply, {ok, #{status := <<"waiting">>, effect := <<"dispatch">>, ticket_ids := [T1, T2, T3], receipt := 3, tickets := TsWait}}} = M:quorum_dispatch(W1, 2, [worker_a, worker_b, worker_c]),
    #{status := active, epoch := 1, retired := false} = maps:get(T1, TsWait),
    #{status := active, epoch := 1, retired := false} = maps:get(T3, TsWait),
    {reply, {ok, #{status := <<"waiting">>, effect := <<"complete">>, answers := [#{ticket_id := T1, value := <<"v1">>}], receipt := 4}}} = M:worker_reply(W1, T1, <<"v1">>),
    {reply, {ok, #{status := <<"final">>, effect := <<"quorum_settled">>, answers := [#{ticket_id := T1, value := <<"v1">>}, #{ticket_id := T2, value := <<"v2">>}], receipt := 5, tickets := TsFinal}}} = M:worker_reply(W1, T2, <<"v2">>),
    #{status := retired, retired := true} = maps:get(T3, TsFinal),
    {reply, {ok, #{status := <<"late">>, reason := <<"retired_ticket">>, receipt := 5, revision := 5}}} = M:worker_reply(W1, T3, <<"late_v3">>),
    io:format("TRACE step=4 quorum_2_of_3=final tickets=[~p,~p,~p] retired=~p late_receipt=5~n", [T1, T2, T3, T3]),

    %% 4b. Explicit cancel on 2-of-3 leaves [F2, F3] feasible, then F2 failure triggers immediate quorum_failed and retires F3
    {reply, {ok, #{status := <<"waiting">>, ticket_ids := [F1, F2, F3], receipt := 6}}} = M:quorum_dispatch(W1, 2, [w1, w2, w3]),
    {reply, {ok, #{status := <<"cancelled">>, effect := <<"cancel">>, ticket_id := F1, receipt := 7}}} = M:cancel(W1, F1),
    {reply, {ok, #{status := <<"late">>, reason := <<"retired_ticket">>, receipt := 7}}} = M:worker_reply(W1, F1, <<"after_cancel">>),
    {reply, {ok, #{status := <<"failed">>, effect := <<"quorum_failed">>, receipt := 8, tickets := FFailTs}}} = M:worker_reply(W1, F2, true, err1),
    #{status := retired, retired := true} = maps:get(F3, FFailTs),
    {reply, {ok, #{status := <<"late">>, reason := <<"retired_ticket">>, receipt := 8}}} = M:worker_reply(W1, F3, <<"too_late_f3">>),
    io:format("TRACE step=4b cancel_and_quorum_fail cancelled=~p failed=~p auto_retired=~p receipt=8~n", [F1, F2, F3]),

    %% 4c. Duplicate quorum_id rejection with fresh sender seq preserves original quorum and active tickets cleanly
    {reply, {ok, #{status := <<"waiting">>, quorum_id := <<"q_dup">>, ticket_ids := [D1, D2, D3], receipt := 9}}} =
        M:request(W1, #{op => quorum_dispatch, sender => dup_sender, seq => 1, quorum_id => <<"q_dup">>, quorum => 2, workers => [d1, d2, d3]}, 5000),
    {reply, {ok, #{status := <<"rejected">>, effect := <<"none">>, reason := <<"duplicate_quorum_id">>, quorum_id := <<"q_dup">>, receipt := 9, revision := 9, tickets := DupTs, quorums := DupQs}}} =
        M:request(W1, #{op => quorum_dispatch, sender => dup_sender, seq => 2, quorum_id => <<"q_dup">>, quorum => 2, workers => [x1, x2, x3]}, 5000),
    9 = maps:size(DupTs),
    #{ticket_ids := [D1, D2, D3], settled := false} = maps:get(<<"q_dup">>, DupQs),
    {reply, {ok, #{status := <<"waiting">>, effect := <<"complete">>, quorum_id := <<"q_dup">>, receipt := 10}}} = M:worker_reply(W1, D1, <<"orig_1">>),
    {reply, {ok, #{status := <<"final">>, effect := <<"quorum_settled">>, quorum_id := <<"q_dup">>, receipt := 11, tickets := DupFinalTs}}} = M:worker_reply(W1, D2, <<"orig_2">>),
    #{status := retired, retired := true} = maps:get(D3, DupFinalTs),
    io:format("TRACE step=4c dup_quorum_rejected=duplicate_quorum_id orig_settled=[~p,~p] retired=~p receipt=11~n", [D1, D2, D3]),

    %% 4d. Cancelling one ticket of 2-of-2 makes quorum impossible immediately, marking failed and retiring remaining ticket
    {reply, {ok, #{status := <<"waiting">>, quorum_id := <<"q_2of2">>, ticket_ids := [I1, I2], receipt := 12}}} =
        M:request(W1, #{op => quorum_dispatch, quorum_id => <<"q_2of2">>, quorum => 2, workers => [i1, i2]}, 5000),
    {reply, {ok, #{status := <<"cancelled">>, effect := <<"quorum_failed">>, quorum_status := <<"failed">>, quorum_id := <<"q_2of2">>, ticket_id := I1, receipt := 13, tickets := ImpTs, quorums := ImpQs}}} = M:cancel(W1, I1),
    #{status := retired, retired := true} = maps:get(I2, ImpTs),
    #{settled := true, outcome := {err, quorum_failed}} = maps:get(<<"q_2of2">>, ImpQs),
    {reply, {ok, #{status := <<"late">>, reason := <<"retired_ticket">>, receipt := 13, revision := 13}}} = M:worker_reply(W1, I2, <<"too_late_i2">>),
    io:format("TRACE step=4d impossible_2of2_cancel=quorum_failed cancelled=~p retired=~p receipt=13~n", [I1, I2]),

    %% 4e. Bounded Profile.MaxPendingTickets (3) + exact snapshot preservation + same-seq retry + explicit 2 then auto [1,3] + recovery
    B = fari_otp_p3_bounded,
    {ok, BPid} = B:start_link(1, #{max_pending_tickets => 99}),
    {ok, #{max_pending_tickets := 3} = BSnap0} = B:stats(BPid),
    {ok, BCkpt0} = B:checkpoint(BPid),
    {reply, {ok, #{status := <<"rejected">>, reason := <<"invalid_quorum_bounds">>, receipt := 0}}} =
        B:request(BPid, #{op => quorum_dispatch, sender => s_retry, seq => 1, quorum => 1, workers => not_a_list}, 5000),
    {ok, BSnap0} = B:stats(BPid),
    {ok, BCkpt0} = B:checkpoint(BPid),
    {reply, {ok, #{status := <<"rejected">>, reason := <<"ticket_budget_exhausted">>, active_tickets := 0, requested_tickets := 4, max_pending_tickets := 3, receipt := 0}}} =
        B:request(BPid, #{op => quorum_dispatch, sender => s_retry, seq => 1, quorum => 2, workers => [w1, w2, w3, w4]}, 5000),
    {ok, BSnap0} = B:stats(BPid),
    {ok, BCkpt0} = B:checkpoint(BPid),
    {reply, {ok, #{status := <<"waiting">>, quorum_id := 2, ticket_ids := [B1, B2], receipt := 1}}} =
        B:request(BPid, #{op => quorum_dispatch, sender => s_retry, seq => 1, quorum_id => 2, quorum => 1, workers => [a, b]}, 5000),
    {ok, #{sender_seqs := #{s_retry := 1}} = BSnap1} = B:stats(BPid),
    {reply, {ok, #{status := <<"rejected">>, reason := <<"ticket_budget_exhausted">>, active_tickets := 2, requested_tickets := 2, receipt := 1}}} =
        B:request(BPid, #{op => quorum_dispatch, sender => s_retry, seq => 2, quorum => 1, workers => [c, d]}, 5000),
    {ok, BSnap1} = B:stats(BPid),
    {reply, {ok, #{status := <<"waiting">>, quorum_id := 1, ticket_ids := [B3], receipt := 2}}} =
        B:request(BPid, #{op => quorum_dispatch, sender => s_retry, seq => 2, quorum => 1, workers => [c]}, 5000),
    {reply, {ok, #{status := <<"final">>, effect := <<"quorum_settled">>, quorum_id := 2, receipt := 3, tickets := BTick3}}} =
        B:worker_reply(BPid, B1, <<"settled_b1">>),
    #{status := retired, retired := true} = maps:get(B2, BTick3),
    #{status := active} = maps:get(B3, BTick3),
    {ok, BSnap3} = B:stats(BPid),
    {reply, {ok, #{status := <<"late">>, reason := <<"retired_ticket">>, receipt := 3}}} =
        B:request(BPid, #{op => worker_reply, sender => s_retry, seq => 3, ticket_id => B2, value => <<"late_b2">>}, 5000),
    {ok, BSnap3} = B:stats(BPid),
    {reply, {ok, #{status := <<"waiting">>, quorum_id := 3, ticket_ids := [B4, B5], receipt := 4}}} =
        B:request(BPid, #{op => quorum_dispatch, sender => s_retry, seq => 3, quorum => 1, workers => [z1, z2]}, 5000),
    {reply, {ok, #{status := <<"final">>, effect := <<"quorum_settled">>, quorum_id := 1, receipt := 5}}} =
        B:worker_reply(BPid, B3, <<"ok_b3">>),
    {reply, {ok, #{status := <<"final">>, effect := <<"quorum_settled">>, quorum_id := 3, receipt := 6}}} =
        B:worker_reply(BPid, B4, <<"ok_b4">>),
    ok = B:stop(BPid),
    io:format("TRACE step=4e bounded_pending_max=3 snap_eq_retry=ok explicit2_then_auto=[2,1,3] recovery_tids=[~p,~p,~p]~n", [B1, B4, B5]),

    %% 5. Compensation + checkpoint restore pin verification before crash
    {reply, {ok, #{status := <<"compensated">>, effect := <<"compensate">>, receipt := 14}}} = M:compensate(W1, <<"refund">>, #{id => 42}),
    {ok, Ckpt1} = M:checkpoint(W1),
    {error, version_pin_mismatch} = M:restore(W1, Ckpt1#{plan_sha256 := <<"tampered">>}),
    io:format("TRACE step=5 compensate_ckpt=ok receipt=14~n"),

    %% 6. Supervisor kill + fresh Epoch 2 + old-epoch rejection unchanged + cancel ticket
    Ref1 = monitor(process, W1),
    exit(W1, kill),
    receive {'DOWN', Ref1, process, W1, killed} -> ok after 2000 -> exit(no_down_w1) end,
    {ok, W2, 2} = wait_worker(Sup, W1, 50),
    {ok, W2Snap0} = M:stats(W2),
    {reply, {ok, #{status := <<"late">>, reason := <<"stale_epoch">>, epoch := 2, receipt := 0}}} = M:request(W2, #{op => submit, epoch => 1, sender => sender_b, seq => 1, payload => {'Inc', 1}}, 5000),
    {ok, W2Snap0} = M:stats(W2),
    {ok, restored} = M:restore(W2, Ckpt1#{epoch := 2}),
    io:format("TRACE step=6 supervisor_restart new_epoch=2 old_epoch_rejected=stale_epoch restored=ok~n"),

    %% 7. Capacity exhaustion: bounded mailbox saturation (sys:suspend deterministic admission cap=3)
    ok = sys:suspend(W2),
    ReqA = M:send_request(W2, #{op => submit, sender => sender_cap, seq => 1, payload => {'Inc', 1}}),
    ReqB = M:send_request(W2, #{op => submit, sender => sender_cap, seq => 2, payload => {'Inc', 1}}),
    ReqC = M:send_request(W2, #{op => submit, sender => sender_cap, seq => 3, payload => {'Inc', 1}}),
    false = is_tuple(ReqA) andalso element(1, ReqA) =:= error,
    false = is_tuple(ReqB) andalso element(1, ReqB) =:= error,
    false = is_tuple(ReqC) andalso element(1, ReqC) =:= error,
    {error, capacity_exhausted} = M:send_request(W2, #{op => submit, sender => sender_cap, seq => 4, payload => {'Inc', 1}}),
    ok = sys:resume(W2),
    {reply, {ok, #{status := <<"accepted">>}}} = gen_server:receive_response(ReqA, 5000),
    {reply, {ok, #{status := <<"accepted">>}}} = gen_server:receive_response(ReqB, 5000),
    {reply, {ok, #{status := <<"accepted">>}}} = gen_server:receive_response(ReqC, 5000),
    io:format("TRACE step=7 mailbox_exhausted=capacity_exhausted limit=3~n"),

    %% 8. Unknown handler fails closed (no silent placeholder acceptance) + step budget exhaustion (max_steps=2)
    {ok, BudPid} = M:start_link(1, #{max_steps => 2, mailbox_limit => 2, backpressure => reject}),
    {ok, BudSnap0} = M:stats(BudPid),
    {reply, {ok, #{status := <<"rejected">>, reason := <<"unknown_handler">>, steps_used := 0, receipt := 0}}} = M:submit(BudPid, b1, 1, 'Reset'),
    {ok, BudSnap0} = M:stats(BudPid),
    {reply, {ok, #{status := <<"accepted">>, steps_used := 1, app_state := #{x := 1}}}} = M:submit(BudPid, b1, 1, {'Inc', 1}),
    {reply, {ok, #{status := <<"accepted">>, steps_used := 2, app_state := #{x := 3}}}} = M:submit(BudPid, b1, 2, {'Inc', 2}),
    {ok, BudSnap} = M:stats(BudPid),
    {reply, {ok, #{status := <<"exhausted">>, reason := <<"budget_exhausted">>, steps_used := 2}}} = M:submit(BudPid, b1, 3, {'Inc', 3}),
    {ok, BudSnap} = M:stats(BudPid),
    M:stop(BudPid),
    io:format("TRACE step=8 step_budget_exhausted=budget_exhausted max_steps=2~n"),

    %% 9. Supervisor restart ceiling exhaustion (max_restarts=2, already used 1 -> 2nd succeeds at epoch 3, 3rd terminates supervisor)
    Ref2 = monitor(process, W2),
    exit(W2, kill),
    receive {'DOWN', Ref2, process, W2, killed} -> ok after 2000 -> exit(no_down_w2) end,
    {ok, W3, 3} = wait_worker(Sup, W2, 50),
    RefSup = monitor(process, Sup),
    exit(W3, kill),
    receive {'DOWN', RefSup, process, Sup, _} -> ok after 2000 -> exit(expected_sup_shutdown) end,
    {error, supervisor_down} = M:worker(Sup),
    io:format("TRACE step=9 restart_ceiling_exhausted=supervisor_down final_epoch=3~n"),
    halt(0).

wait_worker(_Sup, _OldPid, 0) -> {error, timeout};
wait_worker(Sup, OldPid, Attempts) ->
    case fari_otp_p3_test:worker(Sup) of
        {ok, NewPid, Epoch} when NewPid =/= OldPid -> {ok, NewPid, Epoch};
        _ -> timer:sleep(10), wait_worker(Sup, OldPid, Attempts - 1)
    end.
`
	if err := os.WriteFile(driverFile, []byte(driverSrc), 0o600); err != nil {
		t.Fatalf("write driver: %v", err)
	}

	// Compile generated Erlang (gen_server + supervisor + bounded) + driver with -Werror (zero warnings allowed!).
	erlcCmd := exec.Command(erlcBin, "-Werror", "-o", tmpDir, erlFile, supFile, bndFile, driverFile)
	erlcCmd.Dir = tmpDir
	erlcOut, err := erlcCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("erlc -Werror failed: %v\noutput:\n%s", err, erlcOut)
	}

	// Execute live BEAM VM with lean scheduler flags matching Nectere / Fari specs.
	erlCmd := exec.Command(erlBin, "-noshell", "+S", "1:1", "+P", "32768", "+sbwt", "none", "-pa", tmpDir, "-s", "fari_p3_driver", "run")
	erlCmd.Dir = tmpDir
	erlOut, err := erlCmd.CombinedOutput()
	t.Logf("OFFLINE_BEAM_LOG cwd=%s erlc_exit=0 erl_exit=%v\n%s", tmpDir, err == nil, string(erlOut))
	if err != nil {
		t.Fatalf("erl execution failed: %v\noutput:\n%s", err, erlOut)
	}

	for _, want := range []string{
		"TRACE step=1 pure_fn=ok arena_pqueue=15 decision_fold=16",
		"TRACE step=2 supervisor_started epoch=1",
		"TRACE step=3 sender_order=ok receipt=2 revision=2 state_x=6",
		"TRACE step=4 quorum_2_of_3=final",
		"TRACE step=4b cancel_and_quorum_fail",
		"TRACE step=4c dup_quorum_rejected=duplicate_quorum_id",
		"TRACE step=4d impossible_2of2_cancel=quorum_failed",
		"TRACE step=4e bounded_pending_max=3 snap_eq_retry=ok explicit2_then_auto=[2,1,3]",
		"TRACE step=5 compensate_ckpt=ok receipt=14",
		"TRACE step=6 supervisor_restart new_epoch=2 old_epoch_rejected=stale_epoch restored=ok",
		"TRACE step=7 mailbox_exhausted=capacity_exhausted limit=3",
		"TRACE step=8 step_budget_exhausted=budget_exhausted max_steps=2",
		"TRACE step=9 restart_ceiling_exhausted=supervisor_down final_epoch=3",
	} {
		if !strings.Contains(string(erlOut), want) {
			t.Fatalf("missing expected BEAM trace line %q in:\n%s", want, erlOut)
		}
	}

	// Also verify Elixir client wrapper compiles and executes against compiled BEAM!
	if elixircBin, err := beamTool("elixirc"); err == nil {
		if elixirBin, err2 := beamTool("elixir"); err2 == nil {
			elixircCmd := exec.Command(elixircBin, "-o", tmpDir, exFile)
			elixircCmd.Dir = tmpDir
			if exCompileOut, err3 := elixircCmd.CombinedOutput(); err3 != nil {
				t.Fatalf("elixirc failed: %v\noutput:\n%s", err3, exCompileOut)
			}
			exScript := `
mod = Fari.App.TestP3
{:ok, 15} = mod.arena_and_pqueue(12)
{:ok, 16} = mod.decide_step({:Inc, 5}, [1, 2, 8, -4, 99])
{:ok, sup} = mod.start_supervisor(1)
{:ok, w, 1} = mod.worker(sup)
{:reply, {:ok, %{status: "final", receipt: 3}}} =
  (fn ->
    {:reply, {:ok, %{ticket_ids: [t1, t2, t3]}}} = mod.quorum_dispatch(w, 2, [:w1, :w2, :w3])
    {:reply, {:ok, _}} = mod.worker_reply(w, t1, "ok1")
    res = mod.worker_reply(w, t2, "ok2")
    {:reply, {:ok, %{status: "late", reason: "retired_ticket"}}} = mod.worker_reply(w, t3, "late3")
    res
  end).()
IO.puts("ELIXIR_CLIENT_OK sha=" <> mod.source_sha256())
`
			exCmd := exec.Command(elixirBin, "-pa", tmpDir, "-e", exScript)
			exCmd.Dir = tmpDir
			exRunOut, err4 := exCmd.CombinedOutput()
			t.Logf("OFFLINE_ELIXIR_LOG cwd=%s exit=%v\n%s", tmpDir, err4 == nil, string(exRunOut))
			if err4 != nil {
				t.Fatalf("elixir client execution failed: %v\noutput:\n%s", err4, exRunOut)
			}
			if !strings.Contains(string(exRunOut), "ELIXIR_CLIENT_OK") {
				t.Fatalf("missing ELIXIR_CLIENT_OK in output:\n%s", exRunOut)
			}
		}
	}
}
