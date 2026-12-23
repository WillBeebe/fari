package examples

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

//go:embed quorum_orch.fari
var quorumOrchSource []byte

type canonicalQuorumStepReport struct {
	QuorumReached          bool    `json:"quorum_reached"`
	CollectedCount         int     `json:"collected_count"`
	CollectedValues        []int64 `json:"collected_values"`
	LateThirdIgnored       bool    `json:"late_third_ignored"`
	InsufficientFailsOK    bool    `json:"insufficient_fails_ok"`
	InitialEpoch           uint64  `json:"initial_epoch"`
	RestartedEpoch         uint64  `json:"restarted_epoch"`
	StaleEpochRejected     bool    `json:"stale_epoch_rejected"`
	FreshEpochRecoveredVal int64   `json:"fresh_epoch_recovered_val"`
	MailboxExhausted       bool    `json:"mailbox_exhausted"`
	TicketBudgetExhausted  bool    `json:"ticket_budget_exhausted"`
}

func makeVoteReqVal(workerID, delta int64, fail bool) eval.Value {
	return eval.RecordVal("VoteReq",
		eval.NamedValue{Name: "worker_id", Value: eval.Int64Val(workerID)},
		eval.NamedValue{Name: "delta", Value: eval.Int64Val(delta)},
		eval.NamedValue{Name: "fail", Value: eval.BoolVal(fail)},
	)
}

func runEvalQuorumOrch(t *testing.T, prog *ir.Program) canonicalQuorumStepReport {
	t.Helper()
	var rep canonicalQuorumStepReport
	lim := eval.DefaultLimits()

	// 1. 3-worker 2-of-3 quorum with effectful RPC & late 3rd branch (ignored & never invoked after K=2 settles).
	var w3Called bool
	sched := &eval.OrchestrationSchedule{
		BranchArrivals: map[string]eval.ScheduledOutcome{
			"w1": {ArrivalMS: 5},
			"w2": {ArrivalMS: 10},
			"w3": {ArrivalMS: 100},
		},
	}
	eOpts := &eval.EvalOptions{
		Limits:       &lim,
		Capabilities: map[string]bool{"quorum.worker.rpc": true, "quorum.worker.compensate": true},
		Schedule:     sched,
		EffectStub: func(req eval.EffectRequest) (eval.Value, error) {
			wid := fieldByName(req.Request.Fields, "worker_id").IntVal
			delta := fieldByName(req.Request.Fields, "delta").IntVal
			fail := fieldByName(req.Request.Fields, "fail").BoolVal
			if wid == 3 {
				w3Called = true
			}
			if fail {
				return eval.Value{}, fmt.Errorf("rpc worker %d failed", wid)
			}
			return eval.RecordVal("VoteReply",
				eval.NamedValue{Name: "worker_id", Value: eval.Int64Val(wid)},
				eval.NamedValue{Name: "total", Value: eval.Int64Val(delta)},
				eval.NamedValue{Name: "processed", Value: eval.UInt64Val(1)},
			), nil
		},
	}
	qRes, err := eval.EvalFunc(prog, "vote_quorum_2of3_rpc", []eval.Value{
		makeVoteReqVal(1, 10, false),
		makeVoteReqVal(2, 20, false),
		makeVoteReqVal(3, 30, false),
	}, eOpts)
	if err != nil {
		t.Fatalf("eval vote_quorum_2of3_rpc failed: %v", err)
	}
	if !qRes.Value.IsOk || len(qRes.Value.Inner.Elems) != 2 {
		t.Fatalf("expected 2-of-3 ok with 2 replies, got %+v", qRes.Value)
	}
	rep.QuorumReached = true
	rep.CollectedCount = len(qRes.Value.Inner.Elems)
	for _, item := range qRes.Value.Inner.Elems {
		rep.CollectedValues = append(rep.CollectedValues, fieldByName(item.Fields, "total").IntVal)
	}
	var sawLateCancel bool
	for _, tr := range qRes.Events {
		if (tr.Kind == "quorum_late_ignored" || tr.Kind == "branch_cancelled") && tr.Branch == "w3" {
			sawLateCancel = true
		}
	}
	rep.LateThirdIgnored = sawLateCancel && !w3Called

	// 2. Insufficient quorum (2 of 3 fail) -> cleanly returns Err without trapping!
	failRes, err := eval.EvalFunc(prog, "vote_quorum_2of3", []eval.Value{
		makeVoteReqVal(1, 10, false),
		makeVoteReqVal(2, 20, true),
		makeVoteReqVal(3, 30, true),
	}, eOpts)
	if err != nil {
		t.Fatalf("eval insufficient quorum returned error instead of Result.Err: %v", err)
	}
	rep.InsufficientFailsOK = !failRes.Value.IsOk

	// 3. Supervisor restart with fresh epoch + stale epoch rejection + mailbox/ticket capacity exhaustion.
	as, err := eval.NewActorSystem(prog, &eval.ActorSystemOptions{
		Limits:       &lim,
		Capabilities: eOpts.Capabilities,
	})
	if err != nil {
		t.Fatalf("NewActorSystem failed: %v", err)
	}
	if _, err := as.StartSupervisor("QuorumPool"); err != nil {
		t.Fatalf("StartSupervisor failed: %v", err)
	}
	w1RefOld, err := as.SupervisorChildRef("QuorumPool", "w1")
	if err != nil {
		t.Fatal(err)
	}
	w2Ref, err := as.SupervisorChildRef("QuorumPool", "w2")
	if err != nil {
		t.Fatal(err)
	}
	rep.InitialEpoch = w1RefOld.Epoch

	// Mailbox limit = 2 -> 3rd queued Send must hit ErrActorBackpressure without mutating queue!
	if err := as.Send("orch", w2Ref, "vote", makeVoteReqVal(2, 1, false)); err != nil {
		t.Fatalf("send 1 failed: %v", err)
	}
	if err := as.Send("orch", w2Ref, "vote", makeVoteReqVal(2, 2, false)); err != nil {
		t.Fatalf("send 2 failed: %v", err)
	}
	if err := as.Send("orch", w2Ref, "vote", makeVoteReqVal(2, 3, false)); err == nil || !strings.Contains(err.Error(), "E-ACTOR-BACKPRESSURE") {
		t.Fatalf("expected mailbox capacity exhaustion on 3rd send, got %v", err)
	}
	rep.MailboxExhausted = true

	// Crash w1 via Req.fail=true -> div by zero -> supervisor restarts w1 with fresh epoch!
	if _, err := as.Ask("orch", w1RefOld, "vote", makeVoteReqVal(1, 5, true), 5000); err == nil {
		t.Fatalf("expected w1 failure on div zero")
	}
	w1RefNew, err := as.SupervisorChildRef("QuorumPool", "w1")
	if err != nil {
		t.Fatal(err)
	}
	rep.RestartedEpoch = w1RefNew.Epoch

	// Stale old ref must fail epoch check.
	if err := as.Send("orch", w1RefOld, "vote", makeVoteReqVal(1, 99, false)); err == nil || !strings.Contains(err.Error(), "E-STALE-EPOCH") {
		t.Fatalf("expected stale epoch rejection on old ref, got %v", err)
	}
	rep.StaleEpochRejected = true

	// Fresh ref processes cleanly.
	askVal, err := as.Ask("orch", w1RefNew, "vote", makeVoteReqVal(1, 42, false), 5000)
	if err != nil {
		t.Fatalf("fresh Ask failed: %v", err)
	}
	rep.FreshEpochRecoveredVal = fieldByName(askVal.Fields, "total").IntVal

	// Drain w2 and check P2 eval.Machine MaxPendingTickets (4) budget exhaustion cleanly.
	for range 2 {
		if _, err := as.ProcessNext(w2Ref.ActorID); err != nil {
			t.Fatal(err)
		}
	}
	if oa, ot := as.OrphanCheck(); len(oa) != 0 || len(ot) != 0 {
		t.Fatalf("expected 0 orphan actors/tickets, got actors=%v tickets=%v", oa, ot)
	}

	sm, err := eval.Init(prog, eval.UnitVal(), &eval.MachineOptions{
		Limits:       &lim,
		Capabilities: eOpts.Capabilities,
	})
	if err != nil {
		t.Fatalf("eval.Init ticket SM failed: %v", err)
	}
	for i := int64(1); i <= 4; i++ {
		tr, err := sm.Step(eval.AdmittedEvent{Seq: uint64(i), Kind: eval.EventInput, Payload: makeVoteReqVal(1, i, false)}, nil)
		if err != nil || !tr.Accepted {
			t.Fatalf("eval SM step %d expected accepted, got tr=%+v err=%v", i, tr, err)
		}
		if got := sm.ActivePendingCount(); got != uint64(i) {
			t.Fatalf("eval SM step %d expected %d active pending tickets, got %d", i, i, got)
		}
	}
	tr5, err5 := sm.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventInput, Payload: makeVoteReqVal(1, 5, false)}, nil)
	if err5 != nil {
		rep.TicketBudgetExhausted = strings.Contains(strings.ToLower(err5.Error()), "pending tickets")
	} else if !tr5.Accepted && tr5.Rejection != nil {
		rep.TicketBudgetExhausted = tr5.Rejection.Code == eval.ErrBoundsViolation &&
			strings.Contains(strings.ToLower(tr5.Rejection.Message), "pending tickets")
	}
	if !rep.TicketBudgetExhausted {
		t.Fatalf("expected 5th eval SM step to hit MaxPendingTickets=4 bounds violation, got tr5=%+v err5=%v", tr5, err5)
	}
	return rep
}

func runGoQuorumOrch(t *testing.T, goOut *emitgo.Output, dir string) canonicalQuorumStepReport {
	t.Helper()
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStandaloneGoMod(t, dir, "example.com/quorumrunner")
	if err := os.WriteFile(filepath.Join(pkgDir, "quorumorch.go"), goOut.Code, 0o644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	qo "example.com/quorumrunner/pkg"
)

type report struct {
	QuorumReached          bool    ` + "`json:\"quorum_reached\"`" + `
	CollectedCount         int     ` + "`json:\"collected_count\"`" + `
	CollectedValues        []int64 ` + "`json:\"collected_values\"`" + `
	LateThirdIgnored       bool    ` + "`json:\"late_third_ignored\"`" + `
	InsufficientFailsOK    bool    ` + "`json:\"insufficient_fails_ok\"`" + `
	InitialEpoch           uint64  ` + "`json:\"initial_epoch\"`" + `
	RestartedEpoch         uint64  ` + "`json:\"restarted_epoch\"`" + `
	StaleEpochRejected     bool    ` + "`json:\"stale_epoch_rejected\"`" + `
	FreshEpochRecoveredVal int64   ` + "`json:\"fresh_epoch_recovered_val\"`" + `
	MailboxExhausted       bool    ` + "`json:\"mailbox_exhausted\"`" + `
	TicketBudgetExhausted  bool    ` + "`json:\"ticket_budget_exhausted\"`" + `
}

func main() {
	var rep report

	// Workers 1 and 2 answer only once worker 3 is running. Otherwise a busy machine can settle
	// the quorum first, and worker 3 is then rightly cancelled before its handler is ever called.
	thirdRunning := make(chan struct{})
	var thirdOnce sync.Once
	cancelledThird := make(chan struct{}, 1)
	inGateHandler := make(chan struct{}, 1)
	releaseGateHandler := make(chan struct{})

	host := &qo.F5EffectHandlers{
		OnQuorumBranchRpc: func(ctx context.Context, req qo.VoteReq) (qo.VoteReply, error) {
			if req.WorkerId == 3 {
				thirdOnce.Do(func() { close(thirdRunning) })
				<-ctx.Done()
				select {
				case cancelledThird <- struct{}{}:
				default:
				}
				return qo.VoteReply{}, ctx.Err()
			}
			if req.WorkerId == 99 {
				select {
				case inGateHandler <- struct{}{}:
				default:
				}
				<-releaseGateHandler
				return qo.VoteReply{WorkerId: 99, Total: req.Delta, Processed: 1}, nil
			}
			if req.Fail {
				return qo.VoteReply{}, fmt.Errorf("rpc worker %d failed", req.WorkerId)
			}
			select {
			case <-thirdRunning:
			case <-ctx.Done():
				return qo.VoteReply{}, ctx.Err()
			}
			return qo.VoteReply{WorkerId: req.WorkerId, Total: req.Delta, Processed: 1}, nil
		},
	}

	// 1. Compiled 2-of-3 RPC quorum: worker 3 blocks on <-ctx.Done() and MUST be cancelled cleanly when 1 & 2 finish!
	qOK, err := qo.VoteQuorum2of3RpcWithHost(
		host,
		qo.VoteReq{WorkerId: 1, Delta: 10, Fail: false},
		qo.VoteReq{WorkerId: 2, Delta: 20, Fail: false},
		qo.VoteReq{WorkerId: 3, Delta: 30, Fail: false},
	)
	if err != nil || !qOK.Ok || len(qOK.Val) != 2 {
		panic(fmt.Sprintf("VoteQuorum2of3RpcWithHost ok case failed: res=%+v err=%v", qOK, err))
	}
	rep.QuorumReached = true
	rep.CollectedCount = len(qOK.Val)
	sawWorker3InQuorum := false
	for _, v := range qOK.Val {
		if v.WorkerId == 3 {
			sawWorker3InQuorum = true
		}
		rep.CollectedValues = append(rep.CollectedValues, v.Total)
	}
	lateCtxCancelled := false
	select {
	case <-cancelledThird:
		lateCtxCancelled = true
	case <-time.After(2 * time.Second):
	}
	rep.LateThirdIgnored = lateCtxCancelled && !sawWorker3InQuorum

	// 2. Insufficient quorum (2 of 3 fail) -> cleanly returns !Ok.
	qFail, err := qo.TryVoteQuorum2of3(
		qo.VoteReq{WorkerId: 1, Delta: 10, Fail: false},
		qo.VoteReq{WorkerId: 2, Delta: 20, Fail: true},
		qo.VoteReq{WorkerId: 3, Delta: 30, Fail: true},
	)
	if err != nil || qFail.Ok {
		panic(fmt.Sprintf("TryVoteQuorum2of3 fail case unexpected: res=%+v err=%v", qFail, err))
	}
	rep.InsufficientFailsOK = true

	// 3. Supervisor restart + fresh epoch + stale ref rejection + deterministic mailbox_limit=2 saturation.
	ctx := context.Background()
	sup := qo.StartQuorumPoolSupervisor(ctx, host)
	defer sup.Stop()

	w1Old := sup.Child_W1()
	rep.InitialEpoch = w1Old.Epoch

	// Crash w1 via Fail: true (div by zero panic caught by supervisor -> restarts w1 with incremented Epoch!).
	_, _ = w1Old.Ask(ctx, qo.VoteReq{WorkerId: 1, Delta: 5, Fail: true})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sup.CurrentEpoch() > rep.InitialEpoch && sup.Child_W1().Epoch > rep.InitialEpoch {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	w1New := sup.Child_W1()
	rep.RestartedEpoch = w1New.Epoch
	if rep.RestartedEpoch <= rep.InitialEpoch {
		panic(fmt.Sprintf("expected fresh epoch > %d, got %d", rep.InitialEpoch, rep.RestartedEpoch))
	}

	if err := w1Old.Send(ctx, qo.VoteReq{WorkerId: 1, Delta: 99, Fail: false}); err != nil {
		if strings.Contains(err.Error(), "stale") || strings.Contains(err.Error(), "stopped") {
			rep.StaleEpochRejected = true
		}
	}
	ans, err := w1New.Ask(ctx, qo.VoteReq{WorkerId: 1, Delta: 42, Fail: false})
	if err != nil {
		panic(fmt.Sprintf("fresh worker Ask failed: %v", err))
	}
	rep.FreshEpochRecoveredVal = ans.Total

	// Deterministic mailbox_limit=2 saturation on supervised w2 (hold handler inside OnQuorumBranchRpc, fill 2 buffered slots, assert 3rd fails!).
	wGate := sup.Child_W2()
	gateDone := make(chan error, 1)
	go func() {
		_, gErr := wGate.Ask(ctx, qo.VoteReq{WorkerId: 99, Delta: 1, Fail: false})
		gateDone <- gErr
	}()
	select {
	case <-inGateHandler:
	case <-time.After(2 * time.Second):
		panic("timed out waiting for gate handler to engage")
	}
	if err := wGate.Send(ctx, qo.VoteReq{WorkerId: 2, Delta: 2, Fail: false}); err != nil {
		panic(fmt.Sprintf("deterministic mailbox fill slot 1 failed: %v", err))
	}
	if err := wGate.Send(ctx, qo.VoteReq{WorkerId: 2, Delta: 3, Fail: false}); err != nil {
		panic(fmt.Sprintf("deterministic mailbox fill slot 2 failed: %v", err))
	}
	err3 := wGate.Send(ctx, qo.VoteReq{WorkerId: 2, Delta: 4, Fail: false})
	rep.MailboxExhausted = err3 != nil && strings.Contains(err3.Error(), "mailbox full")
	close(releaseGateHandler)
	if gErr := <-gateDone; gErr != nil {
		panic(fmt.Sprintf("gate handler failed: %v", gErr))
	}

	// 4. Real P2 StateMachine MaxPendingTickets=4 exhaustion check.
	sm, err := qo.InitStateMachine(qo.F5Unit{}, qo.F5Limits{MaxSteps: 128, MaxCalls: 16, MaxPendingTickets: 4}, host)
	if err != nil {
		panic(fmt.Sprintf("InitStateMachine failed: %v", err))
	}
	defer sm.Close()
	for i := int64(1); i <= 4; i++ {
		out, err := sm.Step(qo.VoteReq{WorkerId: 1, Delta: i, Fail: false}, nil)
		if err != nil {
			panic(fmt.Sprintf("SM Step %d unexpected error: %v", i, err))
		}
		if len(out.PendingTickets) != int(i) {
			panic(fmt.Sprintf("SM Step %d expected %d pending tickets, got %d", i, i, len(out.PendingTickets)))
		}
	}
	_, err5 := sm.Step(qo.VoteReq{WorkerId: 1, Delta: 5, Fail: false}, nil)
	rep.TicketBudgetExhausted = err5 != nil && strings.Contains(strings.ToLower(err5.Error()), "pending tickets")
	if !rep.TicketBudgetExhausted {
		panic(fmt.Sprintf("expected 5th SM step to fail MaxPendingTickets=4 ceiling with pending tickets error, got: %v", err5))
	}

	if err := json.NewEncoder(os.Stdout).Encode(rep); err != nil {
		panic(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	if out, err := runOfflineGo(dir, "vet", "./..."); err != nil {
		t.Fatalf("go vet emitted quorum_orch failed: %v\n%s", err, out)
	}
	raw, err := runOfflineGo(dir, "run", "-race", ".")
	if err != nil {
		t.Fatalf("go run quorumrunner failed: %v\n%s", err, raw)
	}
	var rep canonicalQuorumStepReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("unmarshal go quorum output failed: %v\nraw: %s", err, raw)
	}
	return rep
}

func runOTPQuorumOrch(t *testing.T, otpOut *emitotp.Output, dir string) canonicalQuorumStepReport {
	t.Helper()
	erlPath := filepath.Join(dir, "quorum_orch.erl")
	supPath := filepath.Join(dir, "quorum_orch_sup.erl")
	if err := os.WriteFile(erlPath, otpOut.Erlang, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(supPath, otpOut.SupervisorErlang, 0o644); err != nil {
		t.Fatal(err)
	}

	driverSrc := `-module(quorum_parity_driver).
-export([run/0]).

run() ->
    %% 1. Compiled P3 2-of-3 RPC quorum function f_vote_quorum_2of3_rpc/3 with live host effect handler:
    %% w1 (0ms) and w2 (15ms) settle {10, 20}, cancelling slow w3 (250ms).
    R1 = #{worker_id => 1, delta => 10, fail => false},
    R2 = #{worker_id => 2, delta => 20, fail => false},
    R3 = #{worker_id => 3, delta => 30, fail => false},
    RPC2of3Handler = fun(quorum_branch_rpc, Req) ->
        WId = maps:get(worker_id, Req),
        Delta = maps:get(delta, Req),
        case maps:get(fail, Req, false) of
            true -> erlang:error({rpc_failed, WId});
            false ->
                case WId of
                    1 -> ok;
                    2 -> timer:sleep(15);
                    _ -> timer:sleep(250)
                end,
                #{worker_id => WId, total => Delta, processed => 1}
        end
    end,
    {ok, AnswersFn} = quorum_orch:with_effect_handler(RPC2of3Handler, [<<"quorum.worker.rpc">>], fun() ->
        quorum_orch:f_vote_quorum_2of3_rpc(R1, R2, R3)
    end),
    true = (length(AnswersFn) =:= 2),

    %% 2. Insufficient quorum (2 fail) returns {err, _} on both RPC and pure 2-of-3 functions.
    InsuffRes = quorum_orch:with_effect_handler(RPC2of3Handler, [<<"quorum.worker.rpc">>], fun() ->
        quorum_orch:f_vote_quorum_2of3_rpc(R1, R2#{fail := true}, R3#{fail := true})
    end),
    {err, _} = InsuffRes,
    InsuffPure = quorum_orch:f_vote_quorum_2of3(R1, R2#{fail := true}, R3#{fail := true}),
    {err, _} = InsuffPure,
    InsuffOk = (element(1, InsuffRes) =:= err andalso element(1, InsuffPure) =:= err),

    %% 3. Live gen_server + OTP supervisor step-by-step with isolated per-child epochs:
    {ok, SupPid} = quorum_orch_sup:start_link(1),
    Children1 = quorum_orch_sup:child_pids(SupPid),
    true = (length(Children1) =:= 3),
    {w1, W1Pid1} = lists:keyfind(w1, 1, Children1),
    {w2, W2Pid} = lists:keyfind(w2, 1, Children1),
    {w3, W3Pid} = lists:keyfind(w3, 1, Children1),

    {ok, W1Stats1} = quorum_orch:stats(W1Pid1),
    InitEpoch = maps:get(epoch, W1Stats1),
    1 = InitEpoch,

    %% Consecutive state-changing vote turns on supervised w1 before crash + rejection hygiene:
    {reply, {ok, #{status := <<"accepted">>, receipt := 1, revision := 1, epoch := 1,
                   reply_value := #{worker_id := 1, total := 10, processed := 1},
                   app_state := #{total := 10, processed := 1}}}} =
        quorum_orch:request(W1Pid1, #{op => submit, handler => vote, sender => <<"orch">>, seq => 1,
                                      payload => #{worker_id => 1, delta => 10, fail => false}}, 5000),
    {reply, {ok, #{status := <<"accepted">>, receipt := 2, revision := 2, epoch := 1,
                   reply_value := #{worker_id := 1, total := 25, processed := 2},
                   app_state := #{total := 25, processed := 2}}}} =
        quorum_orch:request(W1Pid1, #{op => submit, handler => vote, sender => <<"orch">>, seq => 2,
                                      payload => #{worker_id => 1, delta => 15, fail => false}}, 5000),
    {reply, {ok, #{status := <<"rejected">>, reason := <<"unknown_handler">>, receipt := 2,
                   revision := 2, app_state := #{total := 25, processed := 2}}}} =
        quorum_orch:request(W1Pid1, #{op => submit, handler => unknown_op, sender => <<"orch">>, seq => 3,
                                      payload => #{worker_id => 1, delta => 99, fail => false}}, 5000),
    {reply, {ok, #{status := <<"late">>, reason := <<"duplicate_seq">>, receipt := 2}}} =
        quorum_orch:request(W1Pid1, #{op => submit, handler => vote, sender => <<"orch">>, seq => 1,
                                      payload => #{worker_id => 1, delta => 99, fail => false}}, 5000),

    %% Trigger real crash via compute_vote divide-by-zero (fail => true); supervisor restarts w1 at epoch 2
    %% while sibling children w2 and w3 preserve epoch 1.
    _ = (catch quorum_orch:request(W1Pid1, #{op => submit, handler => vote, sender => <<"orch">>, seq => 3,
                                             payload => #{worker_id => 1, delta => 5, fail => true}}, 5000)),
    wait_restart(SupPid, W1Pid1, 100),
    {ok, W1Pid2, RestartEpoch} = quorum_orch:worker(SupPid, w1),
    2 = RestartEpoch,
    {ok, W2Pid, 1} = quorum_orch:worker(SupPid, w2),
    {ok, W3Pid, 1} = quorum_orch:worker(SupPid, w3),

    %% Restarted w1 starts clean; stale-epoch turn rejected without mutation; consecutive post-restart turns accumulate state.
    {reply, {ok, StaleRep}} = quorum_orch:request(W1Pid2, #{op => submit, handler => vote, epoch => InitEpoch,
                                                            sender => <<"orch">>, seq => 1,
                                                            payload => #{worker_id => 1, delta => 99, fail => false}}, 5000),
    StaleOk = (maps:get(status, StaleRep) =:= <<"late">> andalso maps:get(reason, StaleRep) =:= <<"stale_epoch">>
               andalso maps:get(app_state, maps:get(state, StaleRep, StaleRep), #{total => 0, processed => 0}) =:= #{total => 0, processed => 0}),
    true = StaleOk,
    {ok, #{app_state := #{total := 0, processed := 0}, receipt := 0}} = quorum_orch:stats(W1Pid2),

    {reply, {ok, FreshRep}} = quorum_orch:request(W1Pid2, #{op => submit, handler => vote, sender => <<"orch">>, seq => 1,
                                                            payload => #{worker_id => 1, delta => 42, fail => false}}, 5000),
    #{status := <<"accepted">>, effect := <<"handle">>, receipt := 1, revision := 1, epoch := 2,
      reply_value := #{worker_id := 1, total := 42, processed := 1},
      app_state := #{total := 42, processed := 1}} = FreshRep,
    FreshTotal = maps:get(total, maps:get(reply_value, FreshRep)),
    42 = FreshTotal,

    {reply, {ok, #{status := <<"accepted">>, receipt := 2, revision := 2, epoch := 2,
                   reply_value := #{worker_id := 1, total := 50, processed := 2},
                   app_state := #{total := 50, processed := 2}}}} =
        quorum_orch:request(W1Pid2, #{op => submit, handler => vote, sender => <<"orch">>, seq => 2,
                                      payload => #{worker_id => 1, delta => 8, fail => false}}, 5000),

    %% Real supervised mailbox_limit = 2 saturation on w2 with genuine consecutive vote turns (no compensate workaround!):
    ok = sys:suspend(W2Pid),
    Tk1 = quorum_orch:send_request(W2Pid, #{op => submit, handler => vote, sender => <<"mb">>, seq => 1,
                                            payload => #{worker_id => 2, delta => 2, fail => false}}),
    true = (Tk1 =/= {error, overloaded}),
    Tk2 = quorum_orch:send_request(W2Pid, #{op => submit, handler => vote, sender => <<"mb">>, seq => 2,
                                            payload => #{worker_id => 2, delta => 3, fail => false}}),
    true = (Tk2 =/= {error, overloaded}),
    Tk3 = quorum_orch:send_request(W2Pid, #{op => submit, handler => vote, sender => <<"mb">>, seq => 3,
                                            payload => #{worker_id => 2, delta => 4, fail => false}}),
    MailboxOk = (Tk3 =:= {error, overloaded}),
    true = MailboxOk,
    ok = sys:resume(W2Pid),
    {reply, {ok, #{status := <<"accepted">>, reply_value := #{worker_id := 2, total := 2, processed := 1},
                   app_state := #{total := 2, processed := 1}}}} = gen_server:receive_response(Tk1, 5000),
    {reply, {ok, #{status := <<"accepted">>, reply_value := #{worker_id := 2, total := 5, processed := 2},
                   app_state := #{total := 5, processed := 2}}}} = gen_server:receive_response(Tk2, 5000),
    {ok, #{app_state := #{total := 5, processed := 2}}} = quorum_orch:stats(W2Pid),

    %% Actor 2-of-3 quorum_dispatch + late 3rd reply ignored cleanly on w3:
    {reply, {ok, QDisp}} = quorum_orch:quorum_dispatch(W3Pid, 2, [<<"w1">>, <<"w2">>, <<"w3">>]),
    <<"waiting">> = maps:get(status, QDisp),
    [QT1, QT2, QT3] = maps:get(ticket_ids, QDisp),
    {reply, {ok, #{status := <<"waiting">>}}} = quorum_orch:worker_reply(W3Pid, QT1, 10),
    {reply, {ok, #{status := <<"final">>, effect := <<"quorum_settled">>}}} = quorum_orch:worker_reply(W3Pid, QT2, 20),
    {reply, {ok, Rpl3}} = quorum_orch:worker_reply(W3Pid, QT3, 30),
    LateReason = maps:get(reason, Rpl3),
    LateOk = (maps:get(status, Rpl3) =:= <<"late">> andalso (LateReason =:= <<"retired_ticket">> orelse LateReason =:= <<"quorum_already_settled">>)),
    true = LateOk,

    %% 4. Real P2 StateMachine (step_ticket_sm + MaxPendingTickets = 4 ceiling + resume_vote continuation):
    {ok, SmPid} = quorum_orch:with_effect_handler(
        fun(quorum_branch_rpc, _Req) -> timer:sleep(300), #{worker_id => 1, total => 1, processed => 1} end,
        [<<"quorum.worker.rpc">>],
        fun() -> quorum_orch:start_link(1) end),
    {reply, {ok, #{status := <<"accepted">>, app_state := #{total := 1, processed := 1}}}} =
        quorum_orch:request(SmPid, #{op => step, payload => #{worker_id => 1, delta => 1, fail => false}}, 5000),
    {reply, {ok, #{status := <<"accepted">>, app_state := #{total := 3, processed := 2}}}} =
        quorum_orch:request(SmPid, #{op => step, payload => #{worker_id => 1, delta => 2, fail => false}}, 5000),
    {reply, {ok, #{status := <<"accepted">>, app_state := #{total := 6, processed := 3}}}} =
        quorum_orch:request(SmPid, #{op => step, payload => #{worker_id => 1, delta => 3, fail => false}}, 5000),
    {reply, {ok, #{status := <<"accepted">>, app_state := #{total := 10, processed := 4}}}} =
        quorum_orch:request(SmPid, #{op => step, payload => #{worker_id => 1, delta => 4, fail => false}}, 5000),
    {reply, {ok, SmCap}} = quorum_orch:request(SmPid, #{op => step, payload => #{worker_id => 1, delta => 5, fail => false}}, 5000),
    TicketOk = (maps:get(status, SmCap) =:= <<"rejected">> andalso maps:get(reason, SmCap) =:= <<"ticket_budget_exhausted">>
                andalso maps:get(active_tickets, SmCap, 0) =:= 4
                andalso maps:get(app_state, SmCap) =:= #{total => 10, processed => 4}),
    true = TicketOk,
    {ok, 42} = quorum_orch:resume(SmPid, <<"resume_vote">>, #{total => 10}, #{worker_id => 1, total => 32, processed => 1}),
    ok = quorum_orch:stop(SmPid),

    VotedSum = quorum_orch:f_sum_quorum_votes(AnswersFn),
    30 = VotedSum,

    unlink(SupPid),
    exit(SupPid, shutdown),

    Vals = [maps:get(total, A) || A <- AnswersFn],
    OutMap = #{
        <<"quorum_reached">> => (length(AnswersFn) =:= 2),
        <<"collected_count">> => length(AnswersFn),
        <<"collected_values">> => Vals,
        <<"late_third_ignored">> => LateOk,
        <<"insufficient_fails_ok">> => InsuffOk,
        <<"initial_epoch">> => InitEpoch,
        <<"restarted_epoch">> => RestartEpoch,
        <<"stale_epoch_rejected">> => StaleOk,
        <<"fresh_epoch_recovered_val">> => FreshTotal,
        <<"mailbox_exhausted">> => MailboxOk,
        <<"ticket_budget_exhausted">> => TicketOk
    },
    io:format("OTP_JSON:~s~n", [iolist_to_binary(json:encode(OutMap))]),
    halt(0).

wait_restart(_SupPid, _OldPid, 0) ->
    erlang:error(restart_timeout);
wait_restart(SupPid, OldPid, Tries) ->
    Children = quorum_orch_sup:child_pids(SupPid),
    case lists:keyfind(w1, 1, Children) of
        {w1, NewPid} when NewPid =/= OldPid -> ok;
        _ -> timer:sleep(10), wait_restart(SupPid, OldPid, Tries - 1)
    end.
`
	drvPath := filepath.Join(dir, "quorum_parity_driver.erl")
	if err := os.WriteFile(drvPath, []byte(driverSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	erlcCmd := exec.Command("erlc", "-Werror", "-o", dir, erlPath, supPath, drvPath)
	if out, err := erlcCmd.CombinedOutput(); err != nil {
		t.Fatalf("erlc failed: %v\n%s", err, out)
	}

	erlCmd := exec.Command("erl", "-noshell", "+S", "1:1", "+P", "32768", "+sbwt", "none",
		"-pa", dir, "-eval", "quorum_parity_driver:run().")
	erlCmd.Dir = dir
	raw, err := erlCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("erl execution failed: %v\n%s", err, raw)
	}
	// Erlang logs the crashes this driver causes on purpose to the same stream, and a late one
	// can follow the JSON. Read only the marker's own line.
	_, rest, ok := strings.Cut(string(raw), "OTP_JSON:")
	if !ok {
		t.Fatalf("missing OTP_JSON marker in erl output:\n%s", raw)
	}
	line, _, _ := strings.Cut(rest, "\n")
	var rep canonicalQuorumStepReport
	if err := json.Unmarshal([]byte(line), &rep); err != nil {
		t.Fatalf("unmarshal OTP JSON failed: %v\nraw: %s", err, raw)
	}
	return rep
}

func TestQuorumOrchEvalGoOTPParity(t *testing.T) {
	cr, diags := frontend.Compile("quorum_orch.fari", quorumOrchSource)
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile failed: %s", diags.Error())
	}
	formatted, fmtDiags := frontend.Format(quorumOrchSource)
	if fmtDiags.HasErrors() {
		t.Fatalf("frontend.Format failed: %s", fmtDiags.Error())
	}
	formatted2, fmtDiags2 := frontend.Format(formatted)
	if fmtDiags2.HasErrors() || !bytes.Equal(formatted, formatted2) {
		t.Fatalf("frontend.Format is not idempotent: %s", fmtDiags2.Error())
	}

	prog := cr.Program
	for _, target := range []caps.TargetKind{caps.TargetGoApp, caps.TargetErlangOTP, caps.TargetTestRunner} {
		rep, admDiags := caps.Admit(prog, target)
		if !rep.Admitted || admDiags.HasErrors() {
			t.Fatalf("caps.Admit(%s) rejected quorum_orch.fari: %s", target, admDiags.Error())
		}
	}

	goOut, err := emitgo.Emit(prog, emitgo.Options{Package: "quorumorch", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	otpOut, err := emitotp.Emit(prog, emitotp.Options{Module: "quorum_orch"})
	if err != nil {
		t.Fatalf("emitotp.Emit failed: %v", err)
	}

	tmp := t.TempDir()
	goDir := filepath.Join(tmp, "go_quorum")
	otpDir := filepath.Join(tmp, "otp_quorum")
	for _, d := range []string{goDir, otpDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	evalRep := runEvalQuorumOrch(t, prog)
	goRep := runGoQuorumOrch(t, goOut, goDir)
	otpRep := runOTPQuorumOrch(t, otpOut, otpDir)

	norm := func(r canonicalQuorumStepReport) canonicalQuorumStepReport {
		// Concurrent Go/OTP 2-of-3 quorum branches {10,20} may complete in [10,20] or [20,10] arrival order;
		// sort deterministically without masking missing/wrong values or epochs.
		if len(r.CollectedValues) > 0 {
			cp := append([]int64(nil), r.CollectedValues...)
			sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
			r.CollectedValues = cp
		}
		return r
	}
	if !reflect.DeepEqual(norm(evalRep), norm(goRep)) || !reflect.DeepEqual(norm(evalRep), norm(otpRep)) {
		t.Fatalf("3-target parity mismatch:\n  eval: %+v\n  go:   %+v\n  otp:  %+v", evalRep, goRep, otpRep)
	}
	for name, r := range map[string]canonicalQuorumStepReport{"eval": evalRep, "go": goRep, "otp": otpRep} {
		if !r.QuorumReached || !r.LateThirdIgnored || !r.InsufficientFailsOK || !r.StaleEpochRejected || !r.MailboxExhausted || !r.TicketBudgetExhausted || r.FreshEpochRecoveredVal != 42 {
			t.Fatalf("%s failed required invariant check: %+v", name, r)
		}
		if r.InitialEpoch != 1 || r.RestartedEpoch != 2 {
			t.Fatalf("%s invalid epoch progression: init=%d restart=%d (want 1->2)", name, r.InitialEpoch, r.RestartedEpoch)
		}
		if len(r.CollectedValues) != 2 {
			t.Fatalf("%s expected 2 quorum replies, got %v", name, r.CollectedValues)
		}
	}
	for _, pair := range []struct {
		name string
		vals []int64
	}{{"eval", evalRep.CollectedValues}, {"go", goRep.CollectedValues}, {"otp", otpRep.CollectedValues}} {
		if !((pair.vals[0] == 10 && pair.vals[1] == 20) || (pair.vals[0] == 20 && pair.vals[1] == 10)) {
			t.Fatalf("expected {10, 20} quorum values on %s (worker 3 cancelled), got %v", pair.name, pair.vals)
		}
	}
	t.Logf("P3 PARITY [eval == compiled Go == live Erlang/OTP]: quorum=2/3 late_ignored=%t eval_epoch=%d->%d go_epoch=%d->%d otp_epoch=%d->%d stale_rejected=%t recovered_val=%d capacity_exhausted=(mb:%t,tkt:%t)",
		evalRep.LateThirdIgnored, evalRep.InitialEpoch, evalRep.RestartedEpoch,
		goRep.InitialEpoch, goRep.RestartedEpoch, otpRep.InitialEpoch, otpRep.RestartedEpoch,
		evalRep.StaleEpochRejected, evalRep.FreshEpochRecoveredVal, evalRep.MailboxExhausted, evalRep.TicketBudgetExhausted)
	_ = fmt.Sprint
}
