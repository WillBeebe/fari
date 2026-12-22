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
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitOTPPreEmissionRejections(t *testing.T) {
	span := func(line, col int) ir.Span { return sp("bad.fari", line, col) }
	mustReject := func(name string, prog *ir.Program, wantSub ...string) {
		t.Helper()
		_, err := emitotp.Emit(prog, emitotp.Options{Module: "reject_" + name})
		if err == nil {
			t.Fatalf("%s: expected rejection error, got nil", name)
		}
		msg := err.Error()
		for _, want := range wantSub {
			if !strings.Contains(msg, want) {
				t.Fatalf("%s: expected %q in error, got: %s", name, want, msg)
			}
		}
	}

	// 1. Float64 literal (ConstFloat64) rejected with exact span.
	pFConst := ir.NewProgram("rej_fconst")
	pFConst.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprBlock, Type: ir.TInt64(),
			Stmts: []*ir.Stmt{{
				Kind: ir.StmtLet, Name: "x", Type: ir.TBool(),
				Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 1.5, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: span(11, 5)},
				Span:  span(11, 1),
			}},
			Value: ir.EInt(1, ir.TInt64(), span(12, 1)),
			Span:  span(10, 1),
		},
		Span: span(9, 1),
	}}
	mustReject("const_float64", pFConst, "F5-TARGET", "bad.fari:11:5")

	// 2. Float64 OpFloatIsNaN unary op rejected with exact span.
	pFUnary := ir.NewProgram("rej_funary")
	pFUnary.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TBool(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprUnary, UnaryOp: ir.OpFloatIsNaN, Type: ir.TBool(),
			Value: ir.EInt(1, ir.TInt64(), span(15, 7)),
			Span:  span(15, 3),
		},
		Span: span(14, 1),
	}}
	mustReject("op_float_isnan", pFUnary, "F5-TARGET", "bad.fari:15:3")

	// 3. Regex op rejected with exact span.
	pRegex := ir.NewProgram("rej_regex")
	pRegex.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TBool(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 32)}},
		Body: &ir.Expr{
			Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: "^a+$",
			Target: ir.EVar("s", ir.TUtf8(0, 32), span(21, 9)),
			Type:   ir.TBool(),
			Span:   span(21, 4),
		},
		Span: span(20, 1),
	}}
	mustReject("regex", pRegex, "F5-TARGET", "bad.fari:21:4")

	// 4. Channel type / ExprSelect over Channel rejected with exact span.
	chanT := ir.TChannel(ir.TInt64(), 4)
	pChan := ir.NewProgram("rej_chan")
	pChan.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffAwait)),
		Params: []ir.ParamDecl{{Name: "ch", Type: chanT, Span: span(30, 8)}},
		Body: &ir.Expr{
			Kind: ir.ExprSelect, Type: ir.TInt64(),
			SelectArms: []ir.SelectArm{{
				Name:    "c1",
				Source:  ir.EVar("ch", chanT, span(31, 6)),
				BindVar: "v",
				Body:    ir.EVar("v", ir.TInt64(), span(31, 15)),
				Span:    span(31, 2),
			}},
			Span: span(31, 1),
		},
		Span: span(29, 1),
	}}
	mustReject("channel_select", pChan, "F5-TARGET", "bad.fari:30:8")

	// 5. Undeclared callee / effect / spawn actor / compensator fail pre-emission.
	pCall := ir.NewProgram("rej_call")
	pCall.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: ir.ECall("missing_fn", ir.TInt64(), span(41, 4), ir.EInt(1, ir.TInt64(), span(41, 15))),
		Span: span(40, 1),
	}}
	mustReject("undeclared_call", pCall, "F5-", "bad.fari:41:4", "missing_fn")

	pPerf := ir.NewProgram("rej_perf")
	pPerf.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{Kind: ir.ExprPerform, Effect: "missing_eff", Type: ir.TInt64(), Span: span(51, 5)},
		Span: span(50, 1),
	}}
	mustReject("undeclared_perform", pPerf, "F5-", "bad.fari:51:5", "missing_eff")

	pSpawn := ir.NewProgram("rej_spawn")
	pSpawn.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TActorRef("Ghost", ir.TInt64(), ir.TInt64()), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{Kind: ir.ExprSpawn, Actor: "Ghost", Type: ir.TActorRef("Ghost", ir.TInt64(), ir.TInt64()), Span: span(61, 6)},
		Span: span(60, 1),
	}}
	mustReject("undeclared_spawn", pSpawn, "F5-", "bad.fari:61:6", "Ghost")

	pComp := ir.NewProgram("rej_comp")
	pComp.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprCompensate, Compensator: "missing_comp",
			Value: ir.EInt(7, ir.TInt64(), span(71, 20)),
			Type:  ir.TInt64(),
			Span:  span(71, 3),
		},
		Span: span(70, 1),
	}}
	mustReject("undeclared_comp", pComp, "F5-", "bad.fari:71:3", "missing_comp")

	// 6. Float64 cast rejected even when targeting Float64 from valid Int64.
	pFCast := ir.NewProgram("rej_fcast")
	pFCast.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: span(80, 10)}},
		Body: &ir.Expr{
			Kind: ir.ExprBlock, Type: ir.TInt64(),
			Stmts: []*ir.Stmt{{
				Kind: ir.StmtLet, Name: "f", Type: ir.TFloat64(ir.DefaultFloat64Policy()),
				Value: &ir.Expr{
					Kind: ir.ExprCast, Type: ir.TFloat64(ir.DefaultFloat64Policy()),
					Value: ir.EVar("x", ir.TInt64(), span(81, 8)),
					Span:  span(81, 2),
				},
				Span: span(81, 1),
			}},
			Value: ir.EInt(1, ir.TInt64(), span(82, 1)),
			Span:  span(80, 1),
		},
		Span: span(79, 1),
	}}
	mustReject("float64_cast", pFCast, "F5-TARGET", "bad.fari:81:2")

	// 8. Outer-variable assignment inside concurrent race branch rejected pre-emission with exact span.
	pRaceMut := ir.NewProgram("race_mut_bad")
	pRaceMut.Functions = []ir.FuncDecl{{
		Name: "f", Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock)),
		Body: &ir.Expr{
			Kind: ir.ExprBlock, Type: ir.TInt64(), Span: span(90, 1),
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtLet, Name: "x", Mutable: true, Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), span(91, 5)), Span: span(91, 1)},
				{
					Kind: ir.StmtExpr, Span: span(92, 1),
					Expr: &ir.Expr{
						Kind: ir.ExprRace, Type: ir.TInt64(), Span: span(92, 1),
						Branches: []ir.ConcurrentBranch{
							{Name: "a", Expr: &ir.Expr{
								Kind: ir.ExprBlock, Type: ir.TInt64(), Span: span(93, 3),
								Stmts: []*ir.Stmt{{Kind: ir.StmtAssign, Name: "x", Value: ir.EInt(1, ir.TInt64(), span(94, 7)), Span: span(94, 5)}},
								Body:  ir.EInt(1, ir.TInt64(), span(95, 5)),
							}},
							{Name: "b", Expr: ir.EInt(2, ir.TInt64(), span(96, 5))},
						},
					},
				},
			},
			Body: ir.EVar("x", ir.TInt64(), span(97, 3)),
		},
		Span: span(90, 1),
	}}
	mustReject("race_outer_assign", pRaceMut, "F5-TARGET", "bad.fari:94:5", "assignment to outer variable")
}

func TestEmitOTPProtocolsStateMachineEffectsAndDataLiveBEAM(t *testing.T) {
	erlcBin, err := beamTool("erlc")
	if err != nil {
		t.Fatalf("erlc required for live BEAM verification: %v", err)
	}
	erlBin, err := beamTool("erl")
	if err != nil {
		t.Fatalf("erl required for live BEAM verification: %v", err)
	}

	mod := "fari_otp_harden_test"
	prog := ir.NewProgram(mod)
	prog.Source = ir.NewSourceFile(mod+".fari", []byte("// fari5app hardening test fixture\n"))
	prog.Profile.MaxPendingTickets = 2

	recT := ir.TRecord("",
		ir.FieldDecl{Name: "id", Type: ir.TInt64()},
		ir.FieldDecl{Name: "tag", Type: ir.TOption(ir.TUtf8(0, 16)), JsonName: "tag", OmitIfMissing: true},
	)
	fixedT := ir.TFixed(2, 10, ir.RoundHalfEven)
	durS := ir.TDuration(ir.TimeS)
	durMS := ir.TDuration(ir.TimeMS)
	pqDesc8 := ir.TPQueue(ir.TUtf8(0, 16), ir.TInt64(), ir.OrderDesc, 8)
	pqDesc9 := ir.TPQueue(ir.TUtf8(0, 16), ir.TInt64(), ir.OrderDesc, 9)
	pqDesc10 := ir.TPQueue(ir.TUtf8(0, 16), ir.TInt64(), ir.OrderDesc, 10)
	resInt := ir.TResult(ir.TInt64(), ir.TUtf8(0, 64))
	resPayload := ir.TResult(ir.TNamed("PayloadRec"), ir.TUtf8(0, 64))
	resStr := ir.TResult(ir.TUtf8(0, 128), ir.TUtf8(0, 64))

	prog.Types = []ir.TypeDecl{
		{Name: "PayloadRec", Export: true, Body: recT, Span: sp(mod+".fari", 1, 1)},
	}

	prog.Effects = []ir.EffectDecl{
		{
			Name:               "rpc_calc",
			Kind:               ir.EffExternal,
			RequestType:        ir.TInt64(),
			ResultType:         ir.TInt64(),
			RequiredCapability: "calc.rpc",
			MaxCalls:           16,
			MaxRequestBytes:    64,
			MaxResultBytes:     64,
			DeadlineMS:         500,
			Delivery:           ir.DeliveryAtLeastOnceIdempotent,
			Idempotent:         true,
			Span:               sp(mod+".fari", 2, 1),
		},
		{
			Name:               "comp_log",
			Kind:               ir.EffCompensate,
			RequestType:        ir.TInt64(),
			ResultType:         ir.TInt64(),
			RequiredCapability: "comp.log",
			MaxCalls:           16,
			MaxRequestBytes:    64,
			MaxResultBytes:     64,
			DeadlineMS:         500,
			Delivery:           ir.DeliveryAtLeastOnceIdempotent,
			Idempotent:         true,
			Span:               sp(mod+".fari", 3, 1),
		},
	}

	// Fixed-point arithmetic (Scale=2, RoundHalfEven).
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name: "fixed_mul_round", Export: true,
		Params: []ir.ParamDecl{{Name: "a", Type: fixedT}, {Name: "b", Type: fixedT}},
		Return: fixedT, Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprBinary, BinOp: ir.OpDiv, Type: fixedT, Rounding: ir.RoundHalfEven,
			Left: &ir.Expr{
				Kind: ir.ExprBinary, BinOp: ir.OpMul, Type: fixedT, Rounding: ir.RoundHalfEven,
				Left: ir.EVar("a", fixedT, ir.Span{}), Right: ir.EVar("b", fixedT, ir.Span{}),
			},
			Right: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 100, Scale: 2, Type: fixedT},
		},
		Span: sp(mod+".fari", 4, 1),
	})

	// Checked vs Saturating Int8 + shifts.
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name: "int8_ops", Export: true,
		Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt8()}, {Name: "b", Type: ir.TInt8()}},
		Return: ir.TTuple(ir.TInt8(), ir.TInt8()), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprTuple, Type: ir.TTuple(ir.TInt8(), ir.TInt8()),
			Args: []*ir.Expr{
				{Kind: ir.ExprBinary, BinOp: ir.OpAdd, Overflow: ir.OverflowSaturating, Type: ir.TInt8(), Left: ir.EVar("a", ir.TInt8(), ir.Span{}), Right: ir.EVar("b", ir.TInt8(), ir.Span{})},
				{Kind: ir.ExprBinary, BinOp: ir.OpShl, Type: ir.TInt8(), Left: ir.EInt(1, ir.TInt8(), ir.Span{}), Right: ir.EInt(2, ir.TInt8(), ir.Span{})},
			},
		},
		Span: sp(mod+".fari", 5, 1),
	})

	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name: "int8_checked_add", Export: true,
		Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt8()}, {Name: "b", Type: ir.TInt8()}},
		Return: ir.TInt8(), Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprBinary, BinOp: ir.OpAdd, Overflow: ir.OverflowChecked, Type: ir.TInt8(),
			Left: ir.EVar("a", ir.TInt8(), ir.Span{}), Right: ir.EVar("b", ir.TInt8(), ir.Span{}),
		},
		Span: sp(mod+".fari", 6, 1),
	})

	// Duration scaling & cast.
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name: "dur_s_to_ms", Export: true,
		Params: []ir.ParamDecl{{Name: "sec", Type: durS}, {Name: "extra_ms", Type: durMS}},
		Return: durMS, Effects: ir.NewEffectRow(string(ir.EffPure)),
		Body: &ir.Expr{
			Kind: ir.ExprTimeOp, TimeOp: ir.DurationAdd, Type: durMS,
			Args: []*ir.Expr{
				{Kind: ir.ExprCast, Type: durMS, Value: ir.EVar("sec", durS, ir.Span{})},
				ir.EVar("extra_ms", durMS, ir.Span{}),
			},
		},
		Span: sp(mod+".fari", 7, 1),
	})

	// JSON encode / decode / presence.
	jvT := ir.TJsonValue(8, 64)
	prog.Functions = append(prog.Functions,
		ir.FuncDecl{
			Name: "json_roundtrip", Export: true,
			Params: []ir.ParamDecl{{Name: "rec", Type: ir.TNamed("PayloadRec")}},
			Return: resStr, Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Type: resStr,
				Value: ir.EVar("rec", ir.TNamed("PayloadRec"), ir.Span{}),
			},
			Span: sp(mod+".fari", 8, 1),
		},
		ir.FuncDecl{
			Name: "json_decode_rec", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 128)}},
			Return: resPayload, Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Type: resPayload,
				Value: ir.EVar("raw", ir.TUtf8(0, 128), ir.Span{}),
			},
			Span: sp(mod+".fari", 9, 1),
		},
		ir.FuncDecl{
			Name: "json_tag_presence", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: jvT}},
			Return: ir.TJsonPresence(ir.TUtf8(0, 16)), Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Field: "tag",
				Target: ir.EVar("raw", jvT, ir.Span{}),
				Type:   ir.TJsonPresence(ir.TUtf8(0, 16)),
			},
			Span: sp(mod+".fari", 10, 1),
		},
	)

	// StmtRepeat with labeled outer break + CollPQueue OrderDesc with priority.
	pairOptT := ir.TOption(ir.TTuple(ir.TUtf8(0, 16), ir.TInt64()))
	prog.Functions = append(prog.Functions,
		ir.FuncDecl{
			Name: "nested_repeat_break", Export: true,
			Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: ir.TInt64(),
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtRepeat, Label: "outer", MaxIters: 4,
						Body: []*ir.Stmt{
							{
								Kind: ir.StmtRepeat, Label: "inner", MaxIters: 4,
								Body: []*ir.Stmt{
									{Kind: ir.StmtReturn, Value: ir.EInt(99, ir.TInt64(), ir.Span{})},
								},
							},
						},
					},
				},
				Value: ir.EInt(0, ir.TInt64(), ir.Span{}),
			},
			Span: sp(mod+".fari", 11, 1),
		},
		ir.FuncDecl{
			Name: "pqueue_desc_top", Export: true,
			Return: pairOptT, Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: pairOptT,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "q0", Type: pqDesc8, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 8, Type: pqDesc8}},
					{Kind: ir.StmtLet, Name: "q1", Type: pqDesc9, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Type: pqDesc9, Target: ir.EVar("q0", pqDesc8, ir.Span{}), Args: []*ir.Expr{ir.EStr("low", 16, ir.Span{}), ir.EInt(1, ir.TInt64(), ir.Span{})}}},
					{Kind: ir.StmtLet, Name: "q2", Type: pqDesc10, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Type: pqDesc10, Target: ir.EVar("q1", pqDesc9, ir.Span{}), Args: []*ir.Expr{ir.EStr("high", 16, ir.Span{}), ir.EInt(50, ir.TInt64(), ir.Span{})}}},
				},
				Value: &ir.Expr{
					Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Type: pairOptT,
					Target: ir.EVar("q2", pqDesc10, ir.Span{}),
				},
			},
			Span: sp(mod+".fari", 12, 1),
		},
	)

	// Host-handled effect + DeferCompensate LIFO + Checkpoint/Restore.
	prog.Functions = append(prog.Functions,
		ir.FuncDecl{
			Name: "perform_rpc", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64()}},
			Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffExternal), "rpc_calc"),
			Body: &ir.Expr{
				Kind: ir.ExprPerform, Effect: "rpc_calc", Type: ir.TInt64(),
				Value: ir.EVar("n", ir.TInt64(), ir.Span{}),
			},
			Span: sp(mod+".fari", 13, 1),
		},
		ir.FuncDecl{
			Name: "comp_defer_order", Export: true,
			Params: []ir.ParamDecl{{Name: "fail", Type: ir.TBool()}},
			Return: resInt, Effects: ir.NewEffectRow(string(ir.EffPure), string(ir.EffCompensate), "comp_log"),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: resInt,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtDeferCompensate, Compensator: "comp_log", Value: ir.EInt(1, ir.TInt64(), ir.Span{})},
					{Kind: ir.StmtDeferCompensate, Compensator: "comp_log", Value: ir.EInt(2, ir.TInt64(), ir.Span{})},
				},
				Value: &ir.Expr{
					Kind: ir.ExprIf, Type: resInt,
					Cond: ir.EVar("fail", ir.TBool(), ir.Span{}),
					Then: &ir.Expr{Kind: ir.ExprResultErr, Type: resInt, Value: ir.EStr("boom", 16, ir.Span{})},
					Else: &ir.Expr{Kind: ir.ExprResultOk, Type: resInt, Value: ir.EInt(10, ir.TInt64(), ir.Span{})},
				},
			},
			Span: sp(mod+".fari", 14, 1),
		},
		ir.FuncDecl{
			Name: "ckpt_bytes_roundtrip", Export: true,
			Params: []ir.ParamDecl{{Name: "rec", Type: ir.TNamed("PayloadRec")}},
			Return: resPayload, Effects: ir.NewEffectRow(string(ir.EffCheckpoint)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: resPayload,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "b", Type: ir.TBytes(0, 4096), Value: &ir.Expr{Kind: ir.ExprCheckpoint, Type: ir.TBytes(0, 4096), Value: ir.EVar("rec", ir.TNamed("PayloadRec"), ir.Span{})}},
				},
				Value: &ir.Expr{Kind: ir.ExprRestore, Type: resPayload, Value: ir.EVar("b", ir.TBytes(0, 4096), ir.Span{})},
			},
			Span: sp(mod+".fari", 15, 1),
		},
	)

	// Spawn / Ask / Send / Cancel + Ticket perform + Select.
	workerRefT := ir.TActorRef("counter_actor", ir.TInt64(), ir.TInt64())
	tkT := ir.TTicket("rpc_calc", ir.TInt64())
	prog.Functions = append(prog.Functions,
		ir.FuncDecl{
			Name: "spawn_ask_cancel", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TInt64()}},
			Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffSpawn), string(ir.EffSend)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: ir.TInt64(),
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "ref", Type: workerRefT, Value: &ir.Expr{Kind: ir.ExprSpawn, Actor: "counter_actor", Type: workerRefT}},
					{Kind: ir.StmtLet, Name: "ans", Type: ir.TInt64(), Value: &ir.Expr{Kind: ir.ExprAsk, Name: "Add", Type: ir.TInt64(), Target: ir.EVar("ref", workerRefT, ir.Span{}), Value: ir.EVar("v", ir.TInt64(), ir.Span{})}},
					{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprCancel, Type: ir.TUnit(), Target: ir.EVar("ref", workerRefT, ir.Span{})}},
				},
				Value: ir.EVar("ans", ir.TInt64(), ir.Span{}),
			},
			Span: sp(mod+".fari", 16, 1),
		},
		ir.FuncDecl{
			Name: "ticket_select_else", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64()}},
			Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffExternal), string(ir.EffAwait), "rpc_calc"),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: ir.TInt64(),
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "rpc_calc", ContinuationID: "resume_calc", Type: tkT, Value: ir.EVar("n", ir.TInt64(), ir.Span{})}},
				},
				Value: &ir.Expr{
					Kind: ir.ExprSelect, Type: ir.TInt64(), TimeoutMS: 500, DeadlineMS: 500,
					SelectArms: []ir.SelectArm{{
						Name: "tk_arm", Source: ir.EVar("tk", tkT, ir.Span{}), BindVar: "r",
						Body: ir.EVar("r", ir.TInt64(), ir.Span{}),
					}},
				},
			},
			Span: sp(mod+".fari", 17, 1),
		},
		ir.FuncDecl{
			Name: "init_sm", Export: true,
			Return: ir.TInt64(), Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: ir.EInt(0, ir.TInt64(), ir.Span{}),
			Span: sp(mod+".fari", 18, 1),
		},
		ir.FuncDecl{
			Name: "step_sm", Export: true,
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64()}, {Name: "delta", Type: ir.TInt64()}},
			Return: ir.TTuple(ir.TInt64(), tkT), Effects: ir.NewEffectRow(string(ir.EffExternal), string(ir.EffAwait), "rpc_calc"),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: ir.TTuple(ir.TInt64(), tkT),
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "rpc_calc", ContinuationID: "resume_calc", Type: tkT, Value: ir.EVar("delta", ir.TInt64(), ir.Span{})}},
				},
				Value: &ir.Expr{
					Kind: ir.ExprTuple, Type: ir.TTuple(ir.TInt64(), tkT),
					Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), ir.Span{}), ir.EVar("delta", ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{}),
						ir.EVar("tk", tkT, ir.Span{}),
					},
				},
			},
			Span: sp(mod+".fari", 19, 1),
		},
	)

	prog.Protocols = []ir.ProtocolSpec{{
		Name:         "OrderProto",
		Roles:        []string{"client", "server"},
		InitialState: "init",
		Terminals:    []string{"shipped"},
		Transitions: []ir.ProtocolTransition{
			{From: "init", Sender: "client", Receiver: "server", MessageName: "Pay", To: "paid"},
			{From: "paid", Sender: "server", Receiver: "client", MessageName: "Ship", To: "shipped"},
		},
		Span: sp(mod+".fari", 20, 1),
	}}

	prog.Actors = []ir.ActorDecl{{
		Name:            "counter_actor",
		Export:          true,
		StateType:       ir.TInt64(),
		InitExpr:        ir.EInt(0, ir.TInt64(), ir.Span{}),
		MessageType:     ir.TInt64(),
		ReplyType:       ir.TInt64(),
		MailboxLimit:    4,
		Backpressure:    ir.BackpressureReject,
		PerSenderOrder:  true,
		RestartEpochPin: true,
		Budget:          ir.BudgetSpec{MaxSteps: 64, MaxCalls: 64, MaxPendingTickets: 4},
		Handlers: []ir.ActorHandler{{
			Name: "add", MessageName: "Add", ParamName: "delta", ParamType: ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: ir.TTuple(ir.TInt64(), ir.TInt64()),
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "next", Type: ir.TInt64(), Value: ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), ir.Span{}), ir.EVar("delta", ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
				},
				Value: &ir.Expr{
					Kind: ir.ExprTuple, Type: ir.TTuple(ir.TInt64(), ir.TInt64()),
					Args: []*ir.Expr{ir.EVar("next", ir.TInt64(), ir.Span{}), ir.EVar("next", ir.TInt64(), ir.Span{})},
				},
			},
		}},
		Span: sp(mod+".fari", 21, 1),
	}}

	prog.Supervisors = []ir.SupervisorSpec{{
		Name: "multi_sup", Export: true, Strategy: ir.SuperviseOneForOne,
		MaxRestarts: 2, WindowMS: 5000, EpochIncrementOnRestart: true, OnExhausted: "escalate",
		Children: []ir.SupervisedChildSpec{
			{Name: "c1", Actor: "counter_actor", Restart: ir.RestartPermanent, BudgetShare: ir.BudgetSpec{MaxSteps: 32, MaxPendingTickets: 2}, ShutdownDeadlineMS: 1000},
			{Name: "c2", Actor: "counter_actor", Restart: ir.RestartPermanent, BudgetShare: ir.BudgetSpec{MaxSteps: 32, MaxPendingTickets: 2}, ShutdownDeadlineMS: 1000},
		},
		Span: sp(mod+".fari", 22, 1),
	}}

	prog.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_sm", StepFn: "step_sm",
		InputType: ir.TUnit(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: tkT,
		Budget:     ir.BudgetSpec{MaxSteps: 64, MaxPendingTickets: 2},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 2, RequireExactPins: true},
		Continuations: []ir.ContinuationDecl{{
			ID: "resume_calc", Name: "resume_calc", PendingEffect: "rpc_calc",
			LiveCaptures: []ir.FieldDecl{{Name: "saved", Type: ir.TInt64()}},
			ResumeParam:  "rep", ResumeType: ir.TInt64(),
			Body: ir.EBinary(ir.OpAdd, ir.EVar("saved", ir.TInt64(), ir.Span{}), ir.EVar("rep", ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{}),
		}},
		Span: sp(mod+".fari", 23, 1),
	}

	if rep, admDiags := caps.Admit(prog, caps.TargetErlangOTP); !rep.Admitted || admDiags.HasErrors() {
		t.Fatalf("caps.Admit failed: %s", admDiags.Error())
	}

	out, err := emitotp.Emit(prog, emitotp.Options{Module: mod})
	if err != nil {
		t.Fatalf("emitotp.Emit failed: %v", err)
	}

	tmp := t.TempDir()
	erlPath := filepath.Join(tmp, mod+".erl")
	supPath := filepath.Join(tmp, out.SupervisorModule+".erl")
	drvPath := filepath.Join(tmp, "harden_driver.erl")
	if err := os.WriteFile(erlPath, out.Erlang, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(supPath, out.SupervisorErlang, 0o600); err != nil {
		t.Fatal(err)
	}

	driverSrc := `-module(harden_driver).
-export([run/0]).

run() ->
    process_flag(trap_exit, true),
    M = fari_otp_harden_test,

    %% 1. Fixed math + checked/saturating int8 + shift
    {fixed, 375, 2} = M:f_fixed_mul_round({fixed, 150, 2}, {fixed, 250, 2}),
    {127, 4} = M:f_int8_ops(120, 20),
    {'EXIT', {{fari_overflow, 140, -128, 127}, _}} = (catch M:f_int8_checked_add(120, 20)),

    %% 2. Duration scale & cast
    1500 = M:f_dur_s_to_ms(1, 500),

    %% 3. JSON encode/decode/OmitIfMissing/presence/float rejection
    {ok, JBin} = M:f_json_roundtrip(#{id => 7, tag => none}),
    nomatch = string:find(JBin, <<"tag">>),
    {ok, #{id := 7, tag := none}} = M:f_json_decode_rec(JBin),
    {ok, JWithTag} = M:f_json_roundtrip(#{id => 8, tag => {some, <<"ok">>}}),
    {ok, #{id := 8, tag := {some, <<"ok">>}}} = M:f_json_decode_rec(JWithTag),
    {err, _} = M:f_json_decode_rec(<<"{\"id\":1.5}">>),
    missing = M:f_json_tag_presence(#{}),
    null = M:f_json_tag_presence(#{<<"tag">> => null}),
    {value, <<"v">>} = M:f_json_tag_presence(#{<<"tag">> => <<"v">>}),

    %% 4. Repeat early return + PQueue desc order + {Elem, Prio}
    99 = M:f_nested_repeat_break(),
    {some, {<<"high">>, 50}} = M:f_pqueue_desc_top(),

    %% 5. Host effect handler + missing handler + capability check + defer_compensate LIFO + checkpoint/restore
    {'EXIT', {{fari_effect_error, rpc_calc, missing_effect_handler}, _}} = (catch M:f_perform_rpc(5)),
    {'EXIT', {{fari_effect_error, rpc_calc, missing_capability}, _}} =
        (catch M:with_effect_handler(fun(rpc_calc, V) -> V * 2 end, [<<"wrong.cap">>], fun() -> M:f_perform_rpc(5) end)),
    42 = M:with_effect_handler(fun(rpc_calc, V) -> V * 2 end, [<<"calc.rpc">>], fun() -> M:f_perform_rpc(21) end),

    Driver = self(),
    {err, <<"boom">>} = M:with_effect_handler(fun(comp_log, V) ->
        Driver ! {comp_hit, V}, V
    end, [<<"comp.log">>], fun() -> M:f_comp_defer_order(true) end),
    [2, 1] = drain_comps([]),
    {ok, 10} = M:with_effect_handler(fun(comp_log, V) ->
        Driver ! {comp_hit, V}, V
    end, [<<"comp.log">>], fun() -> M:f_comp_defer_order(false) end),
    [] = drain_comps([]),

    {ok, #{id := 9, tag := {some, <<"pin">>}}} = M:f_ckpt_bytes_roundtrip(#{id => 9, tag => {some, <<"pin">>}}),

    %% 6. Spawn + Ask + Cancel & Async Ticket + Select
    9 = M:f_spawn_ask_cancel(9),
    55 = M:with_effect_handler(fun(rpc_calc, V) -> timer:sleep(15), V + 50 end, [<<"calc.rpc">>], fun() -> M:f_ticket_select_else(5) end),

    %% 7. Protocols
    init = M:proto_OrderProto_initial(),
    false = M:proto_OrderProto_is_terminal(paid),
    true = M:proto_OrderProto_is_terminal(shipped),
    {ok, paid} = M:proto_OrderProto_step(init, client, server, 'Pay'),
    {err, <<"invalid_protocol_transition">>} = M:proto_OrderProto_step(init, client, server, 'Ship'),

    %% 8. StateMachine pending ticket budget + continuation resume/4 + negative budget rejection
    {error, invalid_budget} = M:start_link(1, #{max_pending_tickets => -1}),
    {ok, SmPid} = M:with_effect_handler(fun(rpc_calc, V) -> timer:sleep(200), V end, [<<"calc.rpc">>], fun() -> M:start_link(1) end),
    {reply, {ok, #{status := <<"accepted">>, app_state := 10}}} = M:request(SmPid, #{op => step, payload => 10}, 5000),
    {reply, {ok, #{status := <<"accepted">>, app_state := 30}}} = M:request(SmPid, #{op => step, payload => 20}, 5000),
    {reply, {ok, #{status := <<"rejected">>, reason := <<"ticket_budget_exhausted">>, app_state := 30}}} = M:request(SmPid, #{op => step, payload => 99}, 5000),
    {ok, 42} = M:resume(SmPid, <<"resume_calc">>, #{saved => 30}, 12),
    ok = M:stop(SmPid),

    %% 9. Multi-child supervisor per-child epoch isolation + unknown handler rejection
    {ok, SupPid} = fari_otp_harden_test_sup:start_link(1),
    [{c1, C1Pid1}, {c2, C2Pid1}] = lists:sort(fari_otp_harden_test_sup:child_pids(SupPid)),
    {ok, #{epoch := 1}} = M:stats(C1Pid1),
    {ok, #{epoch := 1}} = M:stats(C2Pid1),
    {reply, {ok, #{status := <<"rejected">>, reason := <<"unknown_handler">>, receipt := 0, steps_used := 0}}} = M:request(C1Pid1, #{op => submit, handler => 'Missing', payload => 1}, 5000),
    exit(C1Pid1, kill),
    C1Pid2 = wait_child(SupPid, c1, C1Pid1, 50),
    {ok, #{epoch := 2}} = M:stats(C1Pid2),
    {ok, #{epoch := 1}} = M:stats(C2Pid1),
    exit(SupPid, shutdown),
    receive {'EXIT', SupPid, _} -> ok after 1000 -> ok end,
    io:format("HARDENING_LIVE_OK~n"),
    halt(0).

drain_comps(Acc) ->
    receive {comp_hit, V} -> drain_comps(Acc ++ [V])
    after 0 -> Acc
    end.

wait_child(_Sup, _Id, _Old, 0) -> erlang:error(wait_timeout);
wait_child(Sup, Id, Old, N) ->
    case lists:keyfind(Id, 1, fari_otp_harden_test_sup:child_pids(Sup)) of
        {Id, NewPid} when NewPid =/= Old -> NewPid;
        _ -> timer:sleep(10), wait_child(Sup, Id, Old, N - 1)
    end.
`
	if err := os.WriteFile(drvPath, []byte(driverSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	erlcCmd := exec.Command(erlcBin, "-Werror", "-o", tmp, erlPath, supPath, drvPath)
	erlcCmd.Dir = tmp
	if outB, err := erlcCmd.CombinedOutput(); err != nil {
		t.Fatalf("erlc -Werror failed: %v\n%s", err, outB)
	}
	erlCmd := exec.Command(erlBin, "-noshell", "+S", "1:1", "+P", "32768", "+sbwt", "none", "-pa", tmp, "-s", "harden_driver", "run")
	erlCmd.Dir = tmp
	erlOut, err := erlCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("erl failed: %v\n%s", err, erlOut)
	}
	if !strings.Contains(string(erlOut), "HARDENING_LIVE_OK") {
		t.Fatalf("missing HARDENING_LIVE_OK in:\n%s", erlOut)
	}
}

func TestEmitOTPSeqRaceRepeatAndBytesJSONLiveBEAM(t *testing.T) {
	erlcBin, err := beamTool("erlc")
	if err != nil {
		t.Fatalf("erlc required for live BEAM verification: %v", err)
	}
	erlBin, err := beamTool("erl")
	if err != nil {
		t.Fatalf("erl required for live BEAM verification: %v", err)
	}

	mod := "fari_otp_sem_reg_test"
	prog := ir.NewProgram(mod)
	prog.Source = ir.NewSourceFile(mod+".fari", []byte("// fari5app gen2 semantic regression fixture\n"))

	seq4 := ir.TSeq(ir.TInt64(), 0, 4)
	seqMin1Max2 := ir.TSeq(ir.TInt64(), 1, 2)
	seqMax2 := ir.TSeq(ir.TInt64(), 0, 2)
	resSeqMin1Max2 := ir.TResult(seqMin1Max2, ir.TUtf8(0, 64))
	resSeqMax2 := ir.TResult(seqMax2, ir.TUtf8(0, 64))
	optInt := ir.TOption(ir.TInt64())
	resInt := ir.TResult(ir.TInt64(), ir.TUtf8(0, 64))
	bytes4 := ir.TBytes(0, 4)
	resStr := ir.TResult(ir.TUtf8(0, 64), ir.TUtf8(0, 64))
	resBytes4 := ir.TResult(bytes4, ir.TUtf8(0, 64))
	zipSeq := ir.TSeq(ir.TTuple(ir.TInt64(), ir.TInt64()), 0, 4)

	prog.Effects = []ir.EffectDecl{{
		Name:               "branch_rpc",
		Kind:               ir.EffExternal,
		RequestType:        ir.TInt64(),
		ResultType:         resInt,
		RequiredCapability: "branch.rpc",
		MaxCalls:           16,
		MaxRequestBytes:    64,
		MaxResultBytes:     64,
		DeadlineMS:         500,
		Delivery:           ir.DeliveryAtLeastOnceIdempotent,
		Idempotent:         true,
		Span:               sp(mod+".fari", 1, 1),
	}, {
		Name:               "plain_rpc",
		Kind:               ir.EffExternal,
		RequestType:        ir.TInt64(),
		ResultType:         ir.TInt64(),
		RequiredCapability: "plain.rpc",
		MaxCalls:           16,
		MaxRequestBytes:    64,
		MaxResultBytes:     64,
		DeadlineMS:         500,
		Delivery:           ir.DeliveryAtLeastOnceIdempotent,
		Idempotent:         true,
		Span:               sp(mod+".fari", 2, 1),
	}}

	prog.Functions = []ir.FuncDecl{
		// 1. CollSeqGet -> Option<Int64> + unwrap_or
		{
			Name: "seq_get_opt", Export: true,
			Params:  []ir.ParamDecl{{Name: "xs", Type: seq4}, {Name: "i", Type: ir.TUInt64()}},
			Return:  optInt,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet, Type: optInt,
				Target: ir.EVar("xs", seq4, ir.Span{}),
				Args:   []*ir.Expr{ir.EVar("i", ir.TUInt64(), ir.Span{})},
			},
			Span: sp(mod+".fari", 10, 1),
		},
		{
			Name: "seq_get_unwrap", Export: true,
			Params:  []ir.ParamDecl{{Name: "xs", Type: seq4}, {Name: "i", Type: ir.TUInt64()}},
			Return:  ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprOptionUnwrapOr, Type: ir.TInt64(),
				Target: &ir.Expr{
					Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet, Type: optInt,
					Target: ir.EVar("xs", seq4, ir.Span{}),
					Args:   []*ir.Expr{ir.EVar("i", ir.TUInt64(), ir.Span{})},
				},
				Value: ir.EInt(-1, ir.TInt64(), ir.Span{}),
			},
			Span: sp(mod+".fari", 11, 1),
		},
		// 2. CollSeqSlice (Result bounded Min=1 Max=2 & plain Seq Max=4) + CollSeqZip unequal + bounded CollSeqAppend
		{
			Name: "seq_slice_res", Export: true,
			Params:  []ir.ParamDecl{{Name: "xs", Type: seq4}, {Name: "s", Type: ir.TUInt64()}, {Name: "e", Type: ir.TUInt64()}},
			Return:  resSeqMin1Max2,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Type: resSeqMin1Max2,
				Target: ir.EVar("xs", seq4, ir.Span{}),
				Args:   []*ir.Expr{ir.EVar("s", ir.TUInt64(), ir.Span{}), ir.EVar("e", ir.TUInt64(), ir.Span{})},
			},
			Span: sp(mod+".fari", 12, 1),
		},
		{
			Name: "seq_slice_plain", Export: true,
			Params:  []ir.ParamDecl{{Name: "xs", Type: seq4}, {Name: "s", Type: ir.TUInt64()}, {Name: "e", Type: ir.TUInt64()}},
			Return:  seq4,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Type: seq4,
				Target: ir.EVar("xs", seq4, ir.Span{}),
				Args:   []*ir.Expr{ir.EVar("s", ir.TUInt64(), ir.Span{}), ir.EVar("e", ir.TUInt64(), ir.Span{})},
			},
			Span: sp(mod+".fari", 13, 1),
		},
		{
			Name: "seq_zip_unequal", Export: true,
			Params:  []ir.ParamDecl{{Name: "a", Type: seq4}, {Name: "b", Type: seq4}},
			Return:  zipSeq,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqZip, Type: zipSeq,
				Target: ir.EVar("a", seq4, ir.Span{}),
				Args:   []*ir.Expr{ir.EVar("b", seq4, ir.Span{})},
			},
			Span: sp(mod+".fari", 14, 1),
		},
		{
			Name: "seq_append_bounded", Export: true,
			Params:  []ir.ParamDecl{{Name: "xs", Type: seqMax2}, {Name: "v", Type: ir.TInt64()}},
			Return:  resSeqMax2,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Type: resSeqMax2,
				Target: ir.EVar("xs", seqMax2, ir.Span{}),
				Args:   []*ir.Expr{ir.EVar("v", ir.TInt64(), ir.Span{})},
			},
			Span: sp(mod+".fari", 15, 1),
		},
		// 3. ExprRace: plain branches into plain, Result branches skipping fast err into Result, Result branches unwrapping to plain
		{
			Name: "race_plain_to_plain", Export: true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64()}, {Name: "b", Type: ir.TInt64()}},
			Return:  ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock), string(ir.EffExternal), "plain_rpc"),
			Body: &ir.Expr{
				Kind: ir.ExprRace, Type: ir.TInt64(), DeadlineMS: 500,
				Branches: []ir.ConcurrentBranch{
					{Name: "b1", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "plain_rpc", Type: ir.TInt64(), Value: ir.EVar("a", ir.TInt64(), ir.Span{})}},
					{Name: "b2", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "plain_rpc", Type: ir.TInt64(), Value: ir.EVar("b", ir.TInt64(), ir.Span{})}},
				},
			},
			Span: sp(mod+".fari", 16, 1),
		},
		{
			Name: "race_res_skip_err", Export: true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64()}, {Name: "b", Type: ir.TInt64()}},
			Return:  resInt,
			Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock), string(ir.EffExternal), "branch_rpc"),
			Body: &ir.Expr{
				Kind: ir.ExprRace, Type: resInt, DeadlineMS: 500,
				Branches: []ir.ConcurrentBranch{
					{Name: "b1", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "branch_rpc", Type: resInt, Value: ir.EVar("a", ir.TInt64(), ir.Span{})}},
					{Name: "b2", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "branch_rpc", Type: resInt, Value: ir.EVar("b", ir.TInt64(), ir.Span{})}},
				},
			},
			Span: sp(mod+".fari", 17, 1),
		},
		{
			Name: "race_res_timeout", Export: true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64()}, {Name: "b", Type: ir.TInt64()}},
			Return:  resInt,
			Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock), string(ir.EffExternal), "branch_rpc"),
			Body: &ir.Expr{
				Kind: ir.ExprRace, Type: resInt, DeadlineMS: 40,
				Branches: []ir.ConcurrentBranch{
					{Name: "b1", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "branch_rpc", Type: resInt, Value: ir.EVar("a", ir.TInt64(), ir.Span{})}},
					{Name: "b2", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "branch_rpc", Type: resInt, Value: ir.EVar("b", ir.TInt64(), ir.Span{})}},
				},
			},
			Span: sp(mod+".fari", 18, 1),
		},
		{
			Name: "perform_res_direct", Export: true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64()}},
			Return:  resInt,
			Effects: ir.NewEffectRow(string(ir.EffExternal), "branch_rpc"),
			Body:    &ir.Expr{Kind: ir.ExprPerform, Effect: "branch_rpc", Type: resInt, Value: ir.EVar("a", ir.TInt64(), ir.Span{})},
			Span:    sp(mod+".fari", 18, 20),
		},
		{
			Name: "make_branch_res", Export: true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64()}},
			Return:  resInt,
			Effects: ir.NewEffectRow(string(ir.EffExternal), "plain_rpc"),
			Body: &ir.Expr{
				Kind: ir.ExprIf, Type: resInt,
				Cond: ir.EBinary(ir.OpEq, ir.EVar("a", ir.TInt64(), ir.Span{}), ir.EInt(0, ir.TInt64(), ir.Span{}), ir.TBool(), ir.Span{}),
				Then: &ir.Expr{Kind: ir.ExprResultErr, Type: resInt, Value: ir.EStr("direct_fast_err", 64, ir.Span{})},
				Else: &ir.Expr{Kind: ir.ExprResultOk, Type: resInt, Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "plain_rpc", Type: ir.TInt64(), Value: ir.EVar("a", ir.TInt64(), ir.Span{})}},
			},
			Span: sp(mod+".fari", 18, 30),
		},
		{
			Name: "race_direct_res_skip_err", Export: true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64()}, {Name: "b", Type: ir.TInt64()}},
			Return:  resInt,
			Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock), string(ir.EffExternal), "plain_rpc"),
			Body: &ir.Expr{
				Kind: ir.ExprRace, Type: resInt, DeadlineMS: 500,
				Branches: []ir.ConcurrentBranch{
					{Name: "b1", Expr: ir.ECall("make_branch_res", resInt, ir.Span{}, ir.EVar("a", ir.TInt64(), ir.Span{}))},
					{Name: "b2", Expr: ir.ECall("make_branch_res", resInt, ir.Span{}, ir.EVar("b", ir.TInt64(), ir.Span{}))},
				},
			},
			Span: sp(mod+".fari", 18, 40),
		},
		// 4. ExprRepeat: last body value, continue/break args, non-Unit MaxIters trap
		{
			Name: "repeat_last_body_val", Export: true,
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64()}},
			Return:  ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprRepeat, Label: "last_loop", MaxIters: 3, Type: ir.TInt64(),
				Inits: []ir.LetBinding{{Name: "v", Type: ir.TInt64(), Value: ir.EVar("x", ir.TInt64(), ir.Span{})}},
				Body:  ir.EBinary(ir.OpAdd, ir.EVar("v", ir.TInt64(), ir.Span{}), ir.EInt(5, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{}),
			},
			Span: sp(mod+".fari", 19, 1),
		},
		{
			Name: "repeat_sum_continue_break", Export: true,
			Params:  []ir.ParamDecl{{Name: "limit", Type: ir.TInt64()}},
			Return:  ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprRepeat, Label: "sum_loop", MaxIters: 10, Type: ir.TInt64(),
				Inits: []ir.LetBinding{
					{Name: "i", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), ir.Span{})},
					{Name: "acc", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), ir.Span{})},
				},
				Body: &ir.Expr{
					Kind: ir.ExprIf, Type: ir.TNever(),
					Cond: ir.EBinary(ir.OpGe, ir.EVar("i", ir.TInt64(), ir.Span{}), ir.EVar("limit", ir.TInt64(), ir.Span{}), ir.TBool(), ir.Span{}),
					Then: &ir.Expr{Kind: ir.ExprBreak, Label: "sum_loop", Value: ir.EVar("acc", ir.TInt64(), ir.Span{}), Type: ir.TNever()},
					Else: &ir.Expr{
						Kind: ir.ExprContinue, Label: "sum_loop", Type: ir.TNever(),
						Args: []*ir.Expr{
							ir.EBinary(ir.OpAdd, ir.EVar("i", ir.TInt64(), ir.Span{}), ir.EInt(1, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{}),
							ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TInt64(), ir.Span{}), ir.EVar("i", ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{}),
						},
					},
				},
			},
			Span: sp(mod+".fari", 20, 1),
		},
		{
			Name: "repeat_exhaust_nonunit", Export: true,
			Return:  ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprRepeat, Label: "no_break", MaxIters: 3, Type: ir.TInt64(),
				Inits: []ir.LetBinding{{Name: "i", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), ir.Span{})}},
				Body: &ir.Expr{
					Kind: ir.ExprContinue, Label: "no_break", Type: ir.TNever(),
					Args: []*ir.Expr{ir.EBinary(ir.OpAdd, ir.EVar("i", ir.TInt64(), ir.Span{}), ir.EInt(1, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})},
				},
			},
			Span: sp(mod+".fari", 21, 1),
		},
		// 5. Strict hex JSON Bytes encode/decode + Fixed casts (Int->Fixed, Fixed->Int, Fixed->Fixed)
		{
			Name: "json_encode_bytes", Export: true,
			Params:  []ir.ParamDecl{{Name: "b", Type: bytes4}},
			Return:  resStr,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body:    &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Type: resStr, Value: ir.EVar("b", bytes4, ir.Span{})},
			Span:    sp(mod+".fari", 22, 1),
		},
		{
			Name: "json_decode_bytes", Export: true,
			Params:  []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 64)}},
			Return:  resBytes4,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body:    &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Type: resBytes4, Value: ir.EVar("s", ir.TUtf8(0, 64), ir.Span{})},
			Span:    sp(mod+".fari", 23, 1),
		},
		{
			Name: "cast_int_to_fixed", Export: true,
			Params:  []ir.ParamDecl{{Name: "n", Type: ir.TInt64()}},
			Return:  ir.TFixed(2, 10, ir.RoundHalfEven),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body:    &ir.Expr{Kind: ir.ExprCast, Type: ir.TFixed(2, 10, ir.RoundHalfEven), Value: ir.EVar("n", ir.TInt64(), ir.Span{})},
			Span:    sp(mod+".fari", 24, 1),
		},
		{
			Name: "cast_fixed_to_int_trunc", Export: true,
			Params:  []ir.ParamDecl{{Name: "f", Type: ir.TFixed(2, 10, ir.RoundHalfEven)}},
			Return:  ir.TInt64(),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body:    &ir.Expr{Kind: ir.ExprCast, Type: ir.TInt64(), Rounding: ir.RoundTrunc, Value: ir.EVar("f", ir.TFixed(2, 10, ir.RoundHalfEven), ir.Span{})},
			Span:    sp(mod+".fari", 25, 1),
		},
		{
			Name: "cast_fixed_rescale", Export: true,
			Params:  []ir.ParamDecl{{Name: "f", Type: ir.TFixed(2, 10, ir.RoundHalfEven)}},
			Return:  ir.TFixed(4, 12, ir.RoundHalfEven),
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body:    &ir.Expr{Kind: ir.ExprCast, Type: ir.TFixed(4, 12, ir.RoundHalfEven), Value: ir.EVar("f", ir.TFixed(2, 10, ir.RoundHalfEven), ir.Span{})},
			Span:    sp(mod+".fari", 26, 1),
		},
	}

	if rep, admDiags := caps.Admit(prog, caps.TargetErlangOTP); !rep.Admitted || admDiags.HasErrors() {
		t.Fatalf("caps.Admit failed: %s", admDiags.Error())
	}

	// Cross-check EVERY pure function + race case against reference eval.EvalFunc before live BEAM execution.
	seq1020 := eval.Value{Kind: eval.ValSeq, Cap: 4, Elems: []eval.Value{eval.Int64Val(10), eval.Int64Val(20)}}
	seq102030 := eval.Value{Kind: eval.ValSeq, Cap: 4, Elems: []eval.Value{eval.Int64Val(10), eval.Int64Val(20), eval.Int64Val(30)}}
	seq10203040 := eval.Value{Kind: eval.ValSeq, Cap: 4, Elems: []eval.Value{eval.Int64Val(10), eval.Int64Val(20), eval.Int64Val(30), eval.Int64Val(40)}}
	if r, err := eval.EvalFunc(prog, "seq_get_opt", []eval.Value{seq1020, eval.UInt64Val(0)}, nil); err != nil || !r.Value.IsSome || r.Value.Inner.IntVal != 10 {
		t.Fatalf("eval seq_get_opt(0) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_get_opt", []eval.Value{seq1020, eval.UInt64Val(5)}, nil); err != nil || r.Value.IsSome {
		t.Fatalf("eval seq_get_opt(5) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_get_unwrap", []eval.Value{seq1020, eval.UInt64Val(0)}, nil); err != nil || r.Value.IntVal != 10 {
		t.Fatalf("eval seq_get_unwrap(0) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_get_unwrap", []eval.Value{seq1020, eval.UInt64Val(5)}, nil); err != nil || r.Value.IntVal != -1 {
		t.Fatalf("eval seq_get_unwrap(5) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_slice_res", []eval.Value{seq10203040, eval.UInt64Val(1), eval.UInt64Val(3)}, nil); err != nil || !r.Value.IsOk || len(r.Value.Inner.Elems) != 2 || r.Value.Inner.Elems[0].IntVal != 20 {
		t.Fatalf("eval seq_slice_res(1,3) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_slice_res", []eval.Value{seq102030, eval.UInt64Val(1), eval.UInt64Val(99)}, nil); err != nil || !r.Value.IsOk || len(r.Value.Inner.Elems) != 2 {
		t.Fatalf("eval seq_slice_res(1,99) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_slice_res", []eval.Value{seq1020, eval.UInt64Val(5), eval.UInt64Val(10)}, nil); err != nil || r.Value.IsOk {
		t.Fatalf("eval seq_slice_res(5,10) expected Err, got: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_slice_res", []eval.Value{seq10203040, eval.UInt64Val(0), eval.UInt64Val(3)}, nil); err != nil || r.Value.IsOk {
		t.Fatalf("eval seq_slice_res(0,3) expected Err, got: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_slice_res", []eval.Value{seq102030, eval.UInt64Val(3), eval.UInt64Val(1)}, nil); err != nil || r.Value.IsOk {
		t.Fatalf("eval seq_slice_res(3,1) expected Err, got: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_slice_plain", []eval.Value{seq1020, eval.UInt64Val(5), eval.UInt64Val(10)}, nil); err != nil || len(r.Value.Elems) != 0 {
		t.Fatalf("eval seq_slice_plain(5,10) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_slice_plain", []eval.Value{seq1020, eval.UInt64Val(1), eval.UInt64Val(99)}, nil); err != nil || len(r.Value.Elems) != 1 || r.Value.Elems[0].IntVal != 20 {
		t.Fatalf("eval seq_slice_plain(1,99) unexpected: %+v err=%v", r, err)
	}
	if _, err := eval.EvalFunc(prog, "seq_slice_plain", []eval.Value{seq1020, eval.UInt64Val(3), eval.UInt64Val(1)}, nil); err == nil {
		t.Fatalf("eval seq_slice_plain(3,1) expected bounds error")
	}
	seq123 := eval.Value{Kind: eval.ValSeq, Cap: 4, Elems: []eval.Value{eval.Int64Val(1), eval.Int64Val(2), eval.Int64Val(3)}}
	if r, err := eval.EvalFunc(prog, "seq_zip_unequal", []eval.Value{seq123, seq1020}, nil); err != nil || len(r.Value.Elems) != 2 {
		t.Fatalf("eval seq_zip_unequal unexpected: %+v err=%v", r, err)
	}
	seq1 := eval.Value{Kind: eval.ValSeq, Cap: 2, Elems: []eval.Value{eval.Int64Val(1)}}
	seq12 := eval.Value{Kind: eval.ValSeq, Cap: 2, Elems: []eval.Value{eval.Int64Val(1), eval.Int64Val(2)}}
	if r, err := eval.EvalFunc(prog, "seq_append_bounded", []eval.Value{seq1, eval.Int64Val(2)}, nil); err != nil || !r.Value.IsOk || len(r.Value.Inner.Elems) != 2 {
		t.Fatalf("eval seq_append_bounded ok unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "seq_append_bounded", []eval.Value{seq12, eval.Int64Val(3)}, nil); err != nil || r.Value.IsOk {
		t.Fatalf("eval seq_append_bounded overflow expected Err, got: %+v err=%v", r, err)
	}
	// Eval race cross-check (Decision #306): fast normal Result::Err wins; trapped branch is skipped.
	evalResRaceOpts := &eval.EvalOptions{
		Capabilities: map[string]bool{"branch.rpc": true, "plain.rpc": true},
		EffectStub: func(req eval.EffectRequest) (eval.Value, error) {
			if req.Effect == "branch_rpc" {
				if req.Request.IntVal == 0 {
					return eval.ResultErr(eval.StringVal("fast_err")), nil
				}
				if req.Request.IntVal == -1 {
					return eval.Value{}, fmt.Errorf("branch_trap")
				}
				return eval.ResultOk(eval.Int64Val(77)), nil
			}
			if req.Request.IntVal == 0 {
				return eval.Value{}, fmt.Errorf("plain_trap")
			}
			return eval.Int64Val(55), nil
		},
		Schedule: &eval.OrchestrationSchedule{
			BranchArrivals: map[string]eval.ScheduledOutcome{
				"fast_fail": {ArrivalMS: 1},
				"slow_ok":   {ArrivalMS: 20},
			},
		},
	}
	if r, err := eval.EvalFunc(prog, "race_res_skip_err", []eval.Value{eval.Int64Val(0), eval.Int64Val(1)}, evalResRaceOpts); err != nil || r.Value.IsOk || r.Value.Inner.StrVal != "fast_err" {
		t.Fatalf("eval race_res_skip_err(0,1) expected fast normal Err to win (#306), got %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "race_res_skip_err", []eval.Value{eval.Int64Val(-1), eval.Int64Val(1)}, evalResRaceOpts); err != nil || !r.Value.IsOk || r.Value.Inner.IntVal != 77 {
		t.Fatalf("eval race_res_skip_err(-1,1) expected trapped branch skipped and Ok(77) to win (#306), got %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "race_plain_to_plain", []eval.Value{eval.Int64Val(0), eval.Int64Val(1)}, evalResRaceOpts); err != nil || r.Value.IntVal != 55 {
		t.Fatalf("eval race_plain_to_plain(0,1) expected trapped branch skipped and 55 to win, got %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "repeat_last_body_val", []eval.Value{eval.Int64Val(10)}, nil); err != nil || r.Value.IntVal != 15 {
		t.Fatalf("eval repeat_last_body_val(10) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "repeat_sum_continue_break", []eval.Value{eval.Int64Val(4)}, nil); err != nil || r.Value.IntVal != 6 {
		t.Fatalf("eval repeat_sum_continue_break(4) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "json_encode_bytes", []eval.Value{eval.BytesVal([]byte{0xde, 0xad, 0xbe, 0xef})}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.StrVal != `"deadbeef"` {
		t.Fatalf("eval json_encode_bytes unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "json_decode_bytes", []eval.Value{eval.StringVal(`"deadbeef"`)}, nil); err != nil || !r.Value.IsOk || !bytes.Equal(r.Value.Inner.BytesVal, []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("eval json_decode_bytes(deadbeef) unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "json_decode_bytes", []eval.Value{eval.StringVal(`"not-hex!"`)}, nil); err != nil || r.Value.IsOk {
		t.Fatalf("eval json_decode_bytes(not-hex!) expected Err, got: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "cast_int_to_fixed", []eval.Value{eval.Int64Val(3)}, nil); err != nil || r.Value.IntVal != 300 || r.Value.Scale != 2 {
		t.Fatalf("eval cast_int_to_fixed unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "cast_fixed_to_int_trunc", []eval.Value{eval.FixedVal(375, 2, 10, ir.RoundHalfEven)}, nil); err != nil || r.Value.IntVal != 3 {
		t.Fatalf("eval cast_fixed_to_int_trunc unexpected: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(prog, "cast_fixed_rescale", []eval.Value{eval.FixedVal(150, 2, 10, ir.RoundHalfEven)}, nil); err != nil || r.Value.IntVal != 15000 || r.Value.Scale != 4 {
		t.Fatalf("eval cast_fixed_rescale unexpected: %+v err=%v", r, err)
	}

	out, err := emitotp.Emit(prog, emitotp.Options{Module: mod})
	if err != nil {
		t.Fatalf("emitotp.Emit failed: %v", err)
	}

	tmp := t.TempDir()
	erlPath := filepath.Join(tmp, mod+".erl")
	drvPath := filepath.Join(tmp, "sem_reg_driver.erl")
	if err := os.WriteFile(erlPath, out.Erlang, 0o600); err != nil {
		t.Fatal(err)
	}

	driverSrc := `-module(sem_reg_driver).
-export([run/0]).

run() ->
    M = fari_otp_sem_reg_test,

    %% 1. CollSeqGet returns Option<T> ({some, El} | none) without crashing out of bounds
    {some, 10} = M:f_seq_get_opt([10, 20], 0),
    {some, 20} = M:f_seq_get_opt([10, 20], 1),
    none = M:f_seq_get_opt([10, 20], 5),
    none = M:f_seq_get_opt([], 0),
    10 = M:f_seq_get_unwrap([10, 20], 0),
    -1 = M:f_seq_get_unwrap([10, 20], 5),

    %% 2. CollSeqSlice clamping, inverted range, Min/Max bounds & Result wrapping + SeqZip unequal + SeqAppend cap
    {ok, [20, 30]} = M:f_seq_slice_res([10, 20, 30, 40], 1, 3),
    {ok, [20, 30]} = M:f_seq_slice_res([10, 20, 30], 1, 99),
    {err, SliceErr1} = M:f_seq_slice_res([10, 20], 5, 10),
    true = is_binary(SliceErr1),
    {err, SliceErr2} = M:f_seq_slice_res([10, 20, 30, 40], 0, 3),
    true = is_binary(SliceErr2),
    {err, SliceErr3} = M:f_seq_slice_res([10, 20, 30], 3, 1),
    true = is_binary(SliceErr3),
    [] = M:f_seq_slice_plain([10, 20], 5, 10),
    [20] = M:f_seq_slice_plain([10, 20], 1, 99),
    {'EXIT', {{fari_bounds, <<"seq_slice">>, inverted_range, 3, 1}, _}} = (catch M:f_seq_slice_plain([10, 20], 3, 1)),
    [{1, 10}, {2, 20}] = M:f_seq_zip_unequal([1, 2, 3], [10, 20]),
    {ok, [1, 2]} = M:f_seq_append_bounded([1], 2),
    {err, AppErr} = M:f_seq_append_bounded([1, 2], 3),
    true = is_binary(AppErr),

    %% 3. ExprRace (Decision #306): normally returned Result::Err(e) WINS if observed first;
    %% actual trap/crash is skipped for surviving siblings; all-trapped fails with trap.
    PlainH = fun(plain_rpc, V) ->
        case V of
            0 -> erlang:error(boom_plain);
            1 -> timer:sleep(35), 55;
            _ -> V
        end
    end,
    55 = M:with_effect_handler(PlainH, [<<"plain.rpc">>], fun() -> M:f_race_plain_to_plain(0, 1) end),
    {'EXIT', {boom_plain, _}} = (catch M:with_effect_handler(PlainH, [<<"plain.rpc">>], fun() -> M:f_race_plain_to_plain(0, 0) end)),

    ResH = fun(branch_rpc, V) ->
        case V of
            -1 -> erlang:error(branch_crashed);
            0 -> {err, <<"fast_err">>};
            1 -> timer:sleep(40), {ok, 77};
            2 -> timer:sleep(250), {ok, 88};
            _ -> timer:sleep(15), {err, <<"slow_err">>}
        end
    end,
    {ok, 77} = M:with_effect_handler(ResH, [<<"branch.rpc">>], fun() -> M:f_perform_res_direct(1) end),
    {err, <<"fast_err">>} = M:with_effect_handler(ResH, [<<"branch.rpc">>], fun() -> M:f_perform_res_direct(0) end),
    %% Controlled ordering Case A: branch 1 returns normal Result::Err immediately while branch 2 sleeps 40ms -> Err WINS!
    {err, <<"fast_err">>} = M:with_effect_handler(ResH, [<<"branch.rpc">>], fun() -> M:f_race_res_skip_err(0, 1) end),
    %% Controlled ordering Case B: branch 1 traps/crashes immediately while branch 2 sleeps 40ms -> trapped branch skipped, Ok(77) WINS!
    {ok, 77} = M:with_effect_handler(ResH, [<<"branch.rpc">>], fun() -> M:f_race_res_skip_err(-1, 1) end),
    %% Controlled ordering Case C: direct Result::Err value (not a trap) in fast branch wins immediately!
    {err, <<"direct_fast_err">>} = M:with_effect_handler(PlainH, [<<"plain.rpc">>], fun() -> M:f_race_direct_res_skip_err(0, 1) end),
    %% Timeout on race traps with deadline_exceeded.
    {'EXIT', {deadline_exceeded, _}} = (catch M:with_effect_handler(ResH, [<<"branch.rpc">>], fun() -> M:f_race_res_timeout(2, 2) end)),

    %% 4. ExprRepeat: last normal body value, continue/break args, non-Unit MaxIters trap
    15 = M:f_repeat_last_body_val(10),
    6 = M:f_repeat_sum_continue_break(4),
    {'EXIT', {{fari_bound, repeat_max_iters_exceeded}, _}} = (catch M:f_repeat_exhaust_nonunit()),

    %% 5. Strict hex JSON Bytes encode/decode (rejects non-hex strings & over-max lengths) + Fixed casts
    {ok, <<"\"deadbeef\"">>} = M:f_json_encode_bytes(<<16#de, 16#ad, 16#be, 16#ef>>),
    {ok, <<16#de, 16#ad, 16#be, 16#ef>>} = M:f_json_decode_bytes(<<"\"deadbeef\"">>),
    {err, JsonErr1} = M:f_json_decode_bytes(<<"\"not-hex!\"">>),
    true = is_binary(JsonErr1),
    {err, JsonErr2} = M:f_json_decode_bytes(<<"\"0102030405\"">>),
    true = is_binary(JsonErr2),
    {fixed, 300, 2} = M:f_cast_int_to_fixed(3),
    3 = M:f_cast_fixed_to_int_trunc({fixed, 375, 2}),
    {fixed, 15000, 4} = M:f_cast_fixed_rescale({fixed, 150, 2}),

    io:format("SEM_REG_LIVE_OK~n"),
    halt(0).
`
	if err := os.WriteFile(drvPath, []byte(driverSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	erlcCmd := exec.Command(erlcBin, "-Werror", "-o", tmp, erlPath, drvPath)
	erlcCmd.Dir = tmp
	if outB, err := erlcCmd.CombinedOutput(); err != nil {
		t.Fatalf("erlc -Werror failed: %v\n%s", err, outB)
	}
	erlCmd := exec.Command(erlBin, "-noshell", "+S", "1:1", "+P", "32768", "+sbwt", "none", "-pa", tmp, "-s", "sem_reg_driver", "run")
	erlCmd.Dir = tmp
	erlOut, err := erlCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("erl failed: %v\n%s", err, erlOut)
	}
	if !strings.Contains(string(erlOut), "SEM_REG_LIVE_OK") {
		t.Fatalf("missing SEM_REG_LIVE_OK in:\n%s", erlOut)
	}
}
