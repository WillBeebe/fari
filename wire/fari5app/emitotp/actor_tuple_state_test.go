package emitotp_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildResultTupleActorProgram(mod string) *ir.Program {
	prog := ir.NewProgram(mod)
	prog.Source = ir.NewSourceFile(mod+".fari", []byte("// result 2-tuple state test\nmodule "+mod+"\n"))

	stT := ir.TRecord("", ir.FieldDecl{Name: "sum", Type: ir.TInt64()})
	prog.Types = []ir.TypeDecl{
		{Name: "SumState", Export: true, Body: stT, Span: sp(mod+".fari", 1, 1)},
	}

	nextSum := ir.EBinary(
		ir.OpAdd,
		&ir.Expr{Kind: ir.ExprField, Type: ir.TInt64(), Target: ir.EVar("state", ir.TNamed("SumState"), ir.Span{}), Field: "sum"},
		ir.EVar("n", ir.TInt64(), ir.Span{}),
		ir.TInt64(),
		ir.Span{},
	)
	resTuple := ir.TResult(ir.TTuple(ir.TNamed("SumState"), ir.TInt64()), ir.TUtf8(0, 32))
	okBody := &ir.Expr{
		Kind: ir.ExprResultOk,
		Type: resTuple,
		Value: &ir.Expr{
			Kind: ir.ExprTuple,
			Type: ir.TTuple(ir.TNamed("SumState"), ir.TInt64()),
			Args: []*ir.Expr{
				{Kind: ir.ExprRecord, Type: ir.TNamed("SumState"), TypeName: "SumState", Fields: []ir.FieldInit{{Name: "sum", Value: nextSum}}},
				nextSum,
			},
		},
	}

	prog.Actors = []ir.ActorDecl{
		{
			Name:            "ResultAccum",
			Export:          true,
			StateType:       ir.TNamed("SumState"),
			InitExpr:        &ir.Expr{Kind: ir.ExprRecord, Type: ir.TNamed("SumState"), TypeName: "SumState", Fields: []ir.FieldInit{{Name: "sum", Value: ir.EInt(0, ir.TInt64(), ir.Span{})}}},
			MessageType:     ir.TInt64(),
			ReplyType:       ir.TInt64(),
			MailboxLimit:    4,
			Backpressure:    ir.BackpressureReject,
			PerSenderOrder:  true,
			RestartEpochPin: true,
			Effects:         ir.NewEffectRow(string(ir.EffPure)),
			Budget:          ir.BudgetSpec{MaxSteps: 16, MaxCalls: 8, MaxPendingTickets: 4},
			Handlers: []ir.ActorHandler{
				{
					Name:        "add",
					MessageName: "add",
					ParamName:   "n",
					ParamType:   ir.TInt64(),
					Effects:     ir.NewEffectRow(string(ir.EffPure)),
					Body: &ir.Expr{
						Kind: ir.ExprIf,
						Type: resTuple,
						Cond: ir.EBinary(ir.OpLt, ir.EVar("n", ir.TInt64(), ir.Span{}), ir.EInt(0, ir.TInt64(), ir.Span{}), ir.TBool(), ir.Span{}),
						Then: &ir.Expr{Kind: ir.ExprResultErr, Type: resTuple, Value: ir.EStr("negative", 32, ir.Span{})},
						Else: okBody,
					},
					Span: sp(mod+".fari", 2, 1),
				},
			},
			Span: sp(mod+".fari", 2, 1),
		},
	}
	return prog
}

func buildNestedErrReplyActorProgram(mod string) *ir.Program {
	prog := ir.NewProgram(mod)
	prog.Source = ir.NewSourceFile(mod+".fari", []byte("// nested Result::Err reply tuple test\nmodule "+mod+"\n"))

	stT := ir.TRecord("", ir.FieldDecl{Name: "sum", Type: ir.TInt64()}, ir.FieldDecl{Name: "bad", Type: ir.TInt64()})
	repT := ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))
	prog.Types = []ir.TypeDecl{
		{Name: "NestedState", Export: true, Body: stT, Span: sp(mod+".fari", 1, 1)},
	}
	stVar := ir.EVar("state", ir.TNamed("NestedState"), ir.Span{})
	curSum := &ir.Expr{Kind: ir.ExprField, Type: ir.TInt64(), Target: stVar, Field: "sum"}
	curBad := &ir.Expr{Kind: ir.ExprField, Type: ir.TInt64(), Target: stVar, Field: "bad"}
	nextSum := ir.EBinary(ir.OpAdd, curSum, ir.EVar("n", ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})
	nextBad := ir.EBinary(ir.OpAdd, curBad, ir.EInt(1, ir.TInt64(), ir.Span{}), ir.TInt64(), ir.Span{})

	retPairT := ir.TTuple(ir.TNamed("NestedState"), repT)
	badPair := &ir.Expr{
		Kind: ir.ExprTuple, Type: retPairT,
		Args: []*ir.Expr{
			{Kind: ir.ExprRecord, Type: ir.TNamed("NestedState"), TypeName: "NestedState", Fields: []ir.FieldInit{{Name: "sum", Value: curSum}, {Name: "bad", Value: nextBad}}},
			{Kind: ir.ExprResultErr, Type: repT, Value: ir.EStr("neg_delta", 32, ir.Span{})},
		},
	}
	okPair := &ir.Expr{
		Kind: ir.ExprTuple, Type: retPairT,
		Args: []*ir.Expr{
			{Kind: ir.ExprRecord, Type: ir.TNamed("NestedState"), TypeName: "NestedState", Fields: []ir.FieldInit{{Name: "sum", Value: nextSum}, {Name: "bad", Value: curBad}}},
			{Kind: ir.ExprResultOk, Type: repT, Value: nextSum},
		},
	}

	prog.Actors = []ir.ActorDecl{
		{
			Name:            "NestedErrActor",
			Export:          true,
			StateType:       ir.TNamed("NestedState"),
			InitExpr:        &ir.Expr{Kind: ir.ExprRecord, Type: ir.TNamed("NestedState"), TypeName: "NestedState", Fields: []ir.FieldInit{{Name: "sum", Value: ir.EInt(0, ir.TInt64(), ir.Span{})}, {Name: "bad", Value: ir.EInt(0, ir.TInt64(), ir.Span{})}}},
			MessageType:     ir.TInt64(),
			ReplyType:       repT,
			MailboxLimit:    4,
			Backpressure:    ir.BackpressureReject,
			PerSenderOrder:  true,
			RestartEpochPin: true,
			Effects:         ir.NewEffectRow(string(ir.EffPure)),
			Budget:          ir.BudgetSpec{MaxSteps: 16, MaxCalls: 8, MaxPendingTickets: 4},
			Handlers: []ir.ActorHandler{
				{
					Name: "add", MessageName: "add", ParamName: "n", ParamType: ir.TInt64(),
					Effects: ir.NewEffectRow(string(ir.EffPure)),
					// End with StmtReturn (TypeNever block!) to also exercise #336.1.
					Body: &ir.Expr{
						Kind: ir.ExprBlock, Type: ir.TNever(),
						Stmts: []*ir.Stmt{
							{
								Kind: ir.StmtIf,
								Cond: ir.EBinary(ir.OpLt, ir.EVar("n", ir.TInt64(), ir.Span{}), ir.EInt(0, ir.TInt64(), ir.Span{}), ir.TBool(), ir.Span{}),
								Then: []*ir.Stmt{{Kind: ir.StmtReturn, Value: badPair}},
							},
							{Kind: ir.StmtReturn, Value: okPair},
						},
					},
					Span: sp(mod+".fari", 2, 1),
				},
			},
			Span: sp(mod+".fari", 2, 1),
		},
	}
	return prog
}

func buildReturnNeverResultActorProgram(mod string) *ir.Program {
	prog := buildResultTupleActorProgram(mod)
	// Wrap body in a block ending in StmtReturn (body.Type == TypeNever, #336.1).
	h := &prog.Actors[0].Handlers[0]
	orig := h.Body
	h.Body = &ir.Expr{
		Kind:  ir.ExprBlock,
		Type:  ir.TNever(),
		Stmts: []*ir.Stmt{{Kind: ir.StmtReturn, Value: orig}},
	}
	return prog
}

func buildTupleStateDirectActorProgram(mod string) *ir.Program {
	prog := ir.NewProgram(mod)
	prog.Source = ir.NewSourceFile(mod+".fari", []byte("// tuple state_type direct return test\nmodule "+mod+"\n"))

	pairT := ir.TTuple(ir.TInt64(), ir.TInt64())
	prog.Actors = []ir.ActorDecl{
		{
			Name:           "PairActor",
			Export:         true,
			StateType:      pairT,
			InitExpr:       &ir.Expr{Kind: ir.ExprTuple, Type: pairT, Args: []*ir.Expr{ir.EInt(0, ir.TInt64(), ir.Span{}), ir.EInt(0, ir.TInt64(), ir.Span{})}},
			MessageType:    ir.TInt64(),
			ReplyType:      pairT,
			MailboxLimit:   4,
			Backpressure:   ir.BackpressureReject,
			PerSenderOrder: true,
			Effects:        ir.NewEffectRow(string(ir.EffPure)),
			Budget:         ir.BudgetSpec{MaxSteps: 16, MaxCalls: 8, MaxPendingTickets: 4},
			Handlers: []ir.ActorHandler{
				{
					Name:        "bump",
					MessageName: "bump",
					ParamName:   "d",
					ParamType:   ir.TInt64(),
					Effects:     ir.NewEffectRow(string(ir.EffPure)),
					Body: &ir.Expr{
						Kind: ir.ExprTuple,
						Type: pairT,
						Args: []*ir.Expr{
							ir.EBinary(
								ir.OpAdd,
								&ir.Expr{Kind: ir.ExprTupleIndex, Type: ir.TInt64(), Target: ir.EVar("state", pairT, ir.Span{}), Index: 0},
								ir.EVar("d", ir.TInt64(), ir.Span{}),
								ir.TInt64(),
								ir.Span{},
							),
							ir.EBinary(
								ir.OpAdd,
								&ir.Expr{Kind: ir.ExprTupleIndex, Type: ir.TInt64(), Target: ir.EVar("state", pairT, ir.Span{}), Index: 1},
								ir.EInt(1, ir.TInt64(), ir.Span{}),
								ir.TInt64(),
								ir.Span{},
							),
						},
					},
					Span: sp(mod+".fari", 2, 1),
				},
			},
			Span: sp(mod+".fari", 2, 1),
		},
	}
	return prog
}

func TestEmitOTPMultiTurnTupleStateAccumulation(t *testing.T) {
	erlcBin, err := beamTool("erlc")
	if err != nil {
		t.Fatalf("erlc required for live BEAM verification: %v", err)
	}
	erlBin, err := beamTool("erl")
	if err != nil {
		t.Fatalf("erl required for live BEAM verification: %v", err)
	}

	// 1. Frontend-compiled Fari 5 application whose actor handler returns (NextState, Reply)
	// and reads state.<field> across consecutive turns (hazard bb-17-21310e3a).
	const appSrc = `fari 5
export application accum_tuple_app

export record AccumState
  total: Int64
  count: UInt64
  last_tag: Utf8<0, 32>
end

export record AccumReq
  tag: Utf8<1, 32>
  delta: Int64
end

export record AccumReply
  tag: Utf8<1, 32>
  prev_total: Int64
  new_total: Int64
  count: UInt64
end

export actor Accumulator
  ! {pure}
  state AccumState
  init AccumState { total: 0i64, count: 0u64, last_tag: "" }
  message AccumReq
  reply AccumReply
  mailbox_limit 4
  backpressure reject
  per_sender_order true
  restart_epoch_pin true
  budget max_steps 64 max_pending_tickets 4
  on step (req: AccumReq) ! {pure}
    let next_total: Int64 = state.total + req.delta
    let next_count: UInt64 = state.count + 1u64
    let rep: AccumReply = AccumReply {
      tag: req.tag,
      prev_total: state.total,
      new_total: next_total,
      count: next_count
    }
    let next_st: AccumState = AccumState {
      total: next_total,
      count: next_count,
      last_tag: req.tag
    }
    (next_st, rep)
  end
end

export supervisor AccumSup
  strategy one_for_one
  max_restarts 2
  window 5s
  epoch_increment_on_restart true
  on_exhausted escalate
  child worker actor Accumulator restart permanent shutdown 2s budget max_steps 64 max_pending_tickets 4
end
`
	cr, diags := frontend.Compile("accum_tuple_app.fari", []byte(appSrc))
	if diags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile failed: %s", diags.Error())
	}

	outApp, err := emitotp.Emit(cr.Program, emitotp.Options{Module: "accum_tuple_app"})
	if err != nil {
		t.Fatalf("emitotp.Emit accum_tuple_app failed: %v", err)
	}
	outRes, err := emitotp.Emit(buildResultTupleActorProgram("accum_result_tuple"), emitotp.Options{Module: "accum_result_tuple"})
	if err != nil {
		t.Fatalf("emitotp.Emit accum_result_tuple failed: %v", err)
	}
	outNested, err := emitotp.Emit(buildNestedErrReplyActorProgram("accum_nested_err"), emitotp.Options{Module: "accum_nested_err"})
	if err != nil {
		t.Fatalf("emitotp.Emit accum_nested_err failed: %v", err)
	}
	outNeverRet, err := emitotp.Emit(buildReturnNeverResultActorProgram("accum_never_ret"), emitotp.Options{Module: "accum_never_ret"})
	if err != nil {
		t.Fatalf("emitotp.Emit accum_never_ret failed: %v", err)
	}
	outPair, err := emitotp.Emit(buildTupleStateDirectActorProgram("accum_pair_state"), emitotp.Options{Module: "accum_pair_state"})
	if err != nil {
		t.Fatalf("emitotp.Emit accum_pair_state failed: %v", err)
	}

	tmpDir := t.TempDir()
	files := map[string][]byte{
		"accum_tuple_app.erl":     outApp.Erlang,
		"accum_tuple_app_sup.erl": outApp.SupervisorErlang,
		"accum_result_tuple.erl":  outRes.Erlang,
		"accum_nested_err.erl":    outNested.Erlang,
		"accum_never_ret.erl":     outNeverRet.Erlang,
		"accum_pair_state.erl":    outPair.Erlang,
	}
	var srcPaths []string
	for name, data := range files {
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		srcPaths = append(srcPaths, p)
	}

	driverSrc := `-module(fari_appstate_driver).
-export([run/0]).

run() ->
    process_flag(trap_exit, true),

    %% A. Compiled (NextState, Reply) handler reading state.total & state.count across 4 turns + checkpoint/restore!
    M = accum_tuple_app,
    {ok, Sup} = M:start_supervisor(1),
    {ok, P1, 1} = M:worker(Sup),

    %% Turn 1: 0 + 10 -> total=10, count=1 (unpacked map stored in app_state, NOT {NextSt, Reply}!)
    {reply, {ok, T1}} = M:request(P1, #{op => submit, handler => step, sender => <<"c1">>, seq => 1, payload => #{tag => <<"t1">>, delta => 10}}, 5000),
    <<"accepted">> = maps:get(status, T1),
    #{total := 10, count := 1, last_tag := <<"t1">>} = maps:get(app_state, T1),
    {#{total := 10, count := 1, last_tag := <<"t1">>}, #{tag := <<"t1">>, prev_total := 0, new_total := 10, count := 1}} = maps:get(reply, T1),
    #{tag := <<"t1">>, prev_total := 0, new_total := 10, count := 1} = maps:get(reply_value, T1),
    true = is_process_alive(P1),

    %% Turn 2: reads state.total (10) + 25 = 35, state.count (1) + 1 = 2 (previously crashed with badmap!)
    {reply, {ok, T2}} = M:request(P1, #{op => submit, handler => step, sender => <<"c1">>, seq => 2, payload => #{tag => <<"t2">>, delta => 25}}, 5000),
    <<"accepted">> = maps:get(status, T2),
    #{total := 35, count := 2, last_tag := <<"t2">>} = maps:get(app_state, T2),
    {#{total := 35, count := 2, last_tag := <<"t2">>}, #{tag := <<"t2">>, prev_total := 10, new_total := 35, count := 2}} = maps:get(reply, T2),
    #{tag := <<"t2">>, prev_total := 10, new_total := 35, count := 2} = maps:get(reply_value, T2),
    true = is_process_alive(P1),

    %% Turn 3: reads state.total (35) - 5 = 30, count = 3; check stats() + checkpoint() + restore across epoch 2!
    {reply, {ok, T3}} = M:request(P1, #{op => submit, handler => step, sender => <<"c1">>, seq => 3, payload => #{tag => <<"t3">>, delta => -5}}, 5000),
    #{total := 30, count := 3, last_tag := <<"t3">>} = maps:get(app_state, T3),
    #{tag := <<"t3">>, prev_total := 35, new_total := 30, count := 3} = maps:get(reply_value, T3),
    {ok, #{app_state := #{total := 30, count := 3, last_tag := <<"t3">>}}} = M:stats(P1),
    {ok, Ckpt} = M:checkpoint(P1),
    #{app_state := #{total := 30, count := 3, last_tag := <<"t3">>}} = Ckpt,

    exit(P1, kill),
    {ok, P2, 2} = wait_worker(M, Sup, P1, 50),
    {ok, restored} = M:restore(P2, Ckpt#{epoch := 2}),
    {reply, {ok, T4}} = M:request(P2, #{op => submit, handler => step, sender => <<"c2">>, seq => 1, payload => #{tag => <<"t4">>, delta => 12}}, 5000),
    #{total := 42, count := 4, last_tag := <<"t4">>} = maps:get(app_state, T4),
    #{tag := <<"t4">>, prev_total := 30, new_total := 42, count := 4} = maps:get(reply_value, T4),
    exit(Sup, shutdown),
    receive {'EXIT', Sup, _} -> ok after 1000 -> ok end,
    io:format("TRACE accum_tuple_app turns=4 restored_total=42 count=4 ok=true~n"),

    %% B. Decision #339: Actor handler OUTER Result::Err fails the turn without committing state or
    %% disclosing raw private values, terminating abnormally and restarting via OTP supervision (epoch 1 -> 2).
    RMod = accum_result_tuple,
    {ok, RSup} = RMod:start_supervisor(1),
    {ok, RPid1, 1} = RMod:worker(RSup),
    {reply, {ok, R1}} = RMod:request(RPid1, #{op => submit, handler => add, sender => <<"r">>, seq => 1, payload => 10}, 5000),
    <<"accepted">> = maps:get(status, R1),
    #{sum := 10} = maps:get(app_state, R1),
    10 = maps:get(reply_value, R1),
    RRef1 = monitor(process, RPid1),
    {reply, {error, handler_failed}} = RMod:request(RPid1, #{op => submit, handler => add, sender => <<"r">>, seq => 2, payload => -1}, 5000),
    receive {'DOWN', RRef1, process, RPid1, {fari_actor_failed, handler_err}} -> ok after 2000 -> erlang:error(expected_actor_fail) end,
    {ok, RPid2, 2} = wait_worker(RMod, RSup, RPid1, 50),
    {reply, {ok, R3}} = RMod:request(RPid2, #{op => submit, handler => add, sender => <<"r">>, seq => 1, payload => 5}, 5000),
    <<"accepted">> = maps:get(status, R3),
    #{sum := 5} = maps:get(app_state, R3),
    5 = maps:get(reply_value, R3),
    exit(RSup, shutdown),
    receive {'EXIT', RSup, _} -> ok after 1000 -> ok end,
    io:format("TRACE accum_result_tuple ok=10 outer_err_restarted_epoch=2 fresh_sum=5~n"),

    %% B2. Decision #339 + #336.1: Nested Result::Err reply inside a successful (NextState, Reply) tuple
    %% (returned via StmtReturn / TypeNever block!) commits NextState, stays alive, and delivers {err, <<"neg_delta">>}.
    NMod = accum_nested_err,
    {ok, NPid} = NMod:start_link(1),
    {reply, {ok, N1}} = NMod:request(NPid, #{op => submit, handler => add, sender => <<"n">>, seq => 1, payload => 10}, 5000),
    #{sum := 10, bad := 0} = maps:get(app_state, N1),
    {ok, 10} = maps:get(reply_value, N1),
    {reply, {ok, N2}} = NMod:request(NPid, #{op => submit, handler => add, sender => <<"n">>, seq => 2, payload => -1}, 5000),
    true = is_process_alive(NPid),
    #{sum := 10, bad := 1} = maps:get(app_state, N2),
    {err, <<"neg_delta">>} = maps:get(reply_value, N2),
    {reply, {ok, N3}} = NMod:request(NPid, #{op => submit, handler => add, sender => <<"n">>, seq => 3, payload => 5}, 5000),
    #{sum := 15, bad := 1} = maps:get(app_state, N3),
    {ok, 15} = maps:get(reply_value, N3),
    ok = NMod:stop(NPid),
    io:format("TRACE accum_nested_err alive=true bad=1 final_sum=15~n"),

    %% B3. #336.1: Result<(NextState, Reply), Err> handler whose body ends in return (TypeNever)
    %% MUST unwrap {ok, {Next, Reply}} and preserve updated state across turns.
    VMod = accum_never_ret,
    {ok, VPid} = VMod:start_link(1),
    {reply, {ok, V1}} = VMod:request(VPid, #{op => submit, handler => add, sender => <<"v">>, seq => 1, payload => 7}, 5000),
    #{sum := 7} = maps:get(app_state, V1),
    7 = maps:get(reply_value, V1),
    {reply, {ok, V2}} = VMod:request(VPid, #{op => submit, handler => add, sender => <<"v">>, seq => 2, payload => 8}, 5000),
    #{sum := 15} = maps:get(app_state, V2),
    15 = maps:get(reply_value, V2),
    ok = VMod:stop(VPid),
    io:format("TRACE accum_never_ret sum=15 ok=true~n"),

    %% C. 2-tuple StateType (Int64, Int64) returning NextState directly must NOT tear StateType apart!
    PMod = accum_pair_state,
    {ok, PPid} = PMod:start_link(1),
    {reply, {ok, PRes1}} = PMod:request(PPid, #{op => submit, handler => bump, sender => <<"p">>, seq => 1, payload => 10}, 5000),
    {10, 1} = maps:get(app_state, PRes1),
    {reply, {ok, PRes2}} = PMod:request(PPid, #{op => submit, handler => bump, sender => <<"p">>, seq => 2, payload => 15}, 5000),
    {25, 2} = maps:get(app_state, PRes2),
    ok = PMod:stop(PPid),
    io:format("TRACE accum_pair_state t1={10,1} t2={25,2} ok=true~n"),
    halt(0).

wait_worker(_Mod, _Sup, _OldPid, 0) -> erlang:error(restart_timeout);
wait_worker(Mod, Sup, OldPid, Attempts) ->
    case Mod:worker(Sup) of
        {ok, NewPid, Epoch} when NewPid =/= OldPid -> {ok, NewPid, Epoch};
        _ -> timer:sleep(10), wait_worker(Mod, Sup, OldPid, Attempts - 1)
    end.
`
	drvPath := filepath.Join(tmpDir, "fari_appstate_driver.erl")
	if err := os.WriteFile(drvPath, []byte(driverSrc), 0o600); err != nil {
		t.Fatalf("write driver: %v", err)
	}
	srcPaths = append(srcPaths, drvPath)

	erlcArgs := append([]string{"-Werror", "-o", tmpDir}, srcPaths...)
	if out, err := exec.Command(erlcBin, erlcArgs...).CombinedOutput(); err != nil {
		t.Fatalf("erlc -Werror failed: %v\n%s", err, out)
	}

	erlCmd := exec.Command(erlBin, "-noshell", "+S", "1:1", "+P", "32768", "+sbwt", "none", "-pa", tmpDir, "-s", "fari_appstate_driver", "run")
	erlCmd.Dir = tmpDir
	erlOut, err := erlCmd.CombinedOutput()
	t.Logf("OFFLINE_TUPLE_STATE_BEAM_LOG cwd=%s erlc_exit=0 erl_exit=%v\n%s", tmpDir, err == nil, string(erlOut))
	if err != nil {
		t.Fatalf("erl execution failed: %v\n%s", err, erlOut)
	}

	for _, want := range []string{
		"TRACE accum_tuple_app turns=4 restored_total=42 count=4 ok=true",
		"TRACE accum_result_tuple ok=10 outer_err_restarted_epoch=2 fresh_sum=5",
		"TRACE accum_nested_err alive=true bad=1 final_sum=15",
		"TRACE accum_never_ret sum=15 ok=true",
		"TRACE accum_pair_state t1={10,1} t2={25,2} ok=true",
	} {
		if !strings.Contains(string(erlOut), want) {
			t.Fatalf("missing expected BEAM trace line %q in:\n%s", want, erlOut)
		}
	}
}
