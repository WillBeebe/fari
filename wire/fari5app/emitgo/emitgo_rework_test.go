package emitgo_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitGoReworkDepthClosuresAndOmitIfMissing(t *testing.T) {
	t.Run("max_call_depth_enforced_goroutine_safe", func(t *testing.T) {
		sp := testSpan("depth.fari", 10, 1)
		p := ir.NewProgram("depthguard")
		p.Profile.MaxCallDepth = 5
		p.Functions = []ir.FuncDecl{
			{
				Name: "countdown", Export: true, MaxWork: 64,
				Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
				Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBinary(ir.OpLe, ir.EVar("n", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
					Then: ir.EInt(0, ir.TInt64(), sp),
					Else: ir.EBinary(
						ir.OpAdd,
						ir.EInt(1, ir.TInt64(), sp),
						&ir.Expr{
							Kind: ir.ExprCall, Name: "countdown", Type: ir.TInt64(),
							Args: []*ir.Expr{ir.EBinary(ir.OpSub, ir.EVar("n", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp)},
							Span: sp,
						},
						ir.TInt64(), sp,
					),
					Type: ir.TInt64(), Span: sp,
				},
				Span: sp,
			},
		}
		out, err := emitgo.Emit(p, emitgo.Options{Package: "depthguard", Target: caps.TargetGoLib})
		if err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
		assertStdlibOnlyAndGofmt(t, out)

		driver := `package depthguard

import (
	"strings"
	"sync"
	"testing"
)

func TestDepthGuard(t *testing.T) {
	// MaxCallDepth=5 allows root + 4 recursive calls (n=4 => 5 frames).
	v, err := TryCountdown(4)
	if err != nil || v != 4 {
		t.Fatalf("TryCountdown(4) got (%d, %v), want (4, nil)", v, err)
	}
	// n=5 enters 6 frames > MaxCallDepth 5 => MUST trap F5-BOUND instead of overflowing stack.
	if _, err := TryCountdown(5); err == nil || !strings.Contains(err.Error(), "F5-BOUND") {
		t.Fatalf("TryCountdown(5) expected F5-BOUND trap, got %v", err)
	}
	// Independent goroutines track per-call-chain depth cleanly under -race.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, e := TryCountdown(4)
			if e != nil || got != 4 {
				errs <- e
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent TryCountdown(4) failed: %v", e)
	}
}
`
		runGeneratedModuleOffline(t, "depthguard", out.Code, driver)
	})

	t.Run("higher_order_call_closure_without_make_closure", func(t *testing.T) {
		sp := testSpan("ho.fari", 5, 1)
		p := ir.NewProgram("hocall")
		clT := ir.TClosure("cb", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, false)
		p.Functions = []ir.FuncDecl{
			{
				Name: "apply_cb", Export: true,
				Params: []ir.ParamDecl{{Name: "cb", Type: clT, Span: sp}, {Name: "x", Type: ir.TInt64(), Span: sp}},
				Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprCallClosure, Target: ir.EVar("cb", clT, sp),
					Args: []*ir.Expr{ir.EVar("x", ir.TInt64(), sp)}, Type: ir.TInt64(), Span: sp,
				},
				Span: sp,
			},
		}
		out, err := emitgo.Emit(p, emitgo.Options{Package: "hocall", Target: caps.TargetGoLib})
		if err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
		assertStdlibOnlyAndGofmt(t, out)

		driver := `package hocall

import "testing"

func TestHigherOrderCallbackCompilesAndRuns(t *testing.T) {
	// Zero MakeClosure literals existed in module; dispatcher signature must match (Int64) -> Int64.
	cb := f5ClosureSig_2{
		Tag: "ext",
		fn:  func(depth int, x int64) int64 { return x*2 + 1 },
	}
	if got := ApplyCb(cb, 20); got != 41 {
		t.Fatalf("ApplyCb got %d, want 41", got)
	}
	if _, err := TryApplyCb(f5ClosureSig_2{Tag: "missing"}, 1); err == nil {
		t.Fatal("expected unknown closure tag trap")
	}
}
`
		runGeneratedModuleOffline(t, "hocall", out.Code, driver)
	})

	t.Run("collection_lambdas_dispatch_json_deserialized_closures", func(t *testing.T) {
		sp := testSpan("lambdas.fari", 5, 1)
		p := ir.NewProgram("colllambda")
		clT := ir.TClosure("adder", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, false, ir.ClosureVariant{
			Tag: "adder", EnvFields: []ir.FieldDecl{{Name: "k", Type: ir.TInt64(), Span: sp}}, Span: sp,
		})
		predT := ir.TClosure("gt_lim", []*ir.Type{ir.TInt64()}, ir.TBool(), nil, 8, false, ir.ClosureVariant{
			Tag: "gt_lim", EnvFields: []ir.FieldDecl{{Name: "lim", Type: ir.TInt64(), Span: sp}}, Span: sp,
		})
		seqT := ir.TSeq(ir.TInt64(), 0, 16)
		p.Functions = []ir.FuncDecl{
			{
				Name: "make_adder", Export: true,
				Params: []ir.ParamDecl{{Name: "k", Type: ir.TInt64(), Span: sp}},
				Return: clT,
				Body: &ir.Expr{
					Kind: ir.ExprMakeClosure, ClosureTag: "adder",
					Captures: []ir.CaptureBinding{{Name: "k", Type: ir.TInt64(), Value: ir.EVar("k", ir.TInt64(), sp), Span: sp}},
					Params:   []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
					Body:     ir.EBinary(ir.OpAdd, ir.EVar("x", ir.TInt64(), sp), ir.EVar("k", ir.TInt64(), sp), ir.TInt64(), sp),
					Type:     clT, Span: sp,
				},
				Span: sp,
			},
			{
				Name: "make_gt", Export: true,
				Params: []ir.ParamDecl{{Name: "lim", Type: ir.TInt64(), Span: sp}},
				Return: predT,
				Body: &ir.Expr{
					Kind: ir.ExprMakeClosure, ClosureTag: "gt_lim",
					Captures: []ir.CaptureBinding{{Name: "lim", Type: ir.TInt64(), Value: ir.EVar("lim", ir.TInt64(), sp), Span: sp}},
					Params:   []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
					Body:     ir.EBinary(ir.OpGt, ir.EVar("x", ir.TInt64(), sp), ir.EVar("lim", ir.TInt64(), sp), ir.TBool(), sp),
					Type:     predT, Span: sp,
				},
				Span: sp,
			},
			{
				Name: "map_and_filter", Export: true, MaxWork: 64,
				Params: []ir.ParamDecl{
					{Name: "xs", Type: seqT, Span: sp},
					{Name: "f", Type: clT, Span: sp},
					{Name: "pred", Type: predT, Span: sp},
				},
				Return: seqT,
				Body: &ir.Expr{
					Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter,
					Target: &ir.Expr{
						Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap,
						Target: ir.EVar("xs", seqT, sp), Closure: ir.EVar("f", clT, sp), Type: seqT, Span: sp,
					},
					Closure: ir.EVar("pred", predT, sp), Type: seqT, Span: sp,
				},
				Span: sp,
			},
		}
		out, err := emitgo.Emit(p, emitgo.Options{Package: "colllambda", Target: caps.TargetGoLib})
		if err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
		assertStdlibOnlyAndGofmt(t, out)

		driver := `package colllambda

import (
	"encoding/json"
	"testing"
)

func roundTrip[T any](t *testing.T, v T) T {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDeserializedLambdaDispatch(t *testing.T) {
	fRestored := roundTrip(t, MakeAdder(10))
	pRestored := roundTrip(t, MakeGt(12))
	got := MapAndFilter([]int64{1, 3, 5}, fRestored, pRestored)
	if len(got) != 2 || got[0] != 13 || got[1] != 15 {
		t.Fatalf("MapAndFilter got %v, want [13 15]", got)
	}
}
`
		if !strings.Contains(string(out.Code), "f5Dispatch_") {
			t.Fatalf("expected closure dispatchers in generated output")
		}
		runGeneratedModuleOffline(t, "colllambda", out.Code, driver)
	})

	t.Run("omit_if_missing_json_lit_and_repeat_bound", func(t *testing.T) {
		sp := testSpan("omitjson.fari", 15, 1)
		p := ir.NewProgram("omitjson")
		itemT := ir.TRecord("",
			ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 32), Span: sp},
			ir.FieldDecl{Name: "note", Type: ir.TOption(ir.TUtf8(0, 32)), OmitIfMissing: true, Span: sp},
			ir.FieldDecl{Name: "tag", Type: ir.TUtf8(0, 32), JsonName: "tag_name", OmitIfMissing: true, Span: sp},
			ir.FieldDecl{Name: "nums", Type: ir.TJsonPresence(ir.TSeq(ir.TInt64(), 0, 8)), OmitIfMissing: true, Span: sp},
		)
		p.Types = []ir.TypeDecl{
			{Name: "OptItem", Export: true, Body: itemT, Span: sp},
		}
		p.Functions = []ir.FuncDecl{
			{
				Name: "make_item", Export: true,
				Params: []ir.ParamDecl{{Name: "id", Type: ir.TUtf8(1, 32), Span: sp}},
				Return: ir.TNamed("OptItem"),
				Body: &ir.Expr{
					Kind: ir.ExprRecord, TypeName: "OptItem", Type: ir.TNamed("OptItem"),
					Fields: []ir.FieldInit{
						{Name: "id", Value: ir.EVar("id", ir.TUtf8(1, 32), sp), Span: sp},
						{Name: "note", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TUtf8(0, 32)), Span: sp}, Span: sp},
						{Name: "tag", Value: ir.EStr("", 32, sp), Span: sp},
						{Name: "nums", Value: &ir.Expr{
							Kind: ir.ExprJsonLit, JsonKind: ir.JsonArray,
							Args: []*ir.Expr{ir.EInt(7, ir.TInt64(), sp), ir.EInt(9, ir.TInt64(), sp)},
							Type: ir.TJsonPresence(ir.TSeq(ir.TInt64(), 0, 8)), Span: sp,
						}, Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
			{
				Name: "repeat_exhaust_nonunit", Export: true, MaxWork: 32,
				Params: []ir.ParamDecl{{Name: "stop", Type: ir.TBool(), Span: sp}},
				Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprRepeat, Label: "rp", MaxIters: 3,
					Body: &ir.Expr{
						Kind: ir.ExprIf,
						Cond: ir.EVar("stop", ir.TBool(), sp),
						Then: &ir.Expr{Kind: ir.ExprBreak, Label: "rp", Value: ir.EInt(42, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
						Else: ir.EInt(0, ir.TInt64(), sp),
						Type: ir.TInt64(), Span: sp,
					},
					Type: ir.TInt64(), Span: sp,
				},
				Span: sp,
			},
		}
		out, err := emitgo.Emit(p, emitgo.Options{Package: "omitjson", Target: caps.TargetGoLib})
		if err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
		assertStdlibOnlyAndGofmt(t, out)

		driver := `package omitjson

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOmitIfMissingAndRepeatTrap(t *testing.T) {
	// JsonLit array targeting JsonPresence<Seq<Int64>> works cleanly without F5Unit bug.
	it := MakeItem("doc1")
	if it.Nums.State != F5JsonPresentValue || len(it.Nums.Val) != 2 || it.Nums.Val[0] != 7 || it.Nums.Val[1] != 9 {
		t.Fatalf("unexpected nums JsonPresence: %+v", it.Nums)
	}
	raw, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	// note (None) and tag ("") MUST be omitted when OmitIfMissing=true.
	if strings.Contains(string(raw), "\"note\"") || strings.Contains(string(raw), "\"tag_name\"") {
		t.Fatalf("expected omitted OmitIfMissing fields in JSON, got %s", string(raw))
	}
	// Unmarshal with omitted OmitIfMissing fields MUST succeed.
	var dec OptItem
	if err := json.Unmarshal([]byte(` + "`{\"id\":\"doc2\"}`" + `), &dec); err != nil {
		t.Fatalf("expected OmitIfMissing decode to succeed, got %v", err)
	}
	if dec.Id != "doc2" || dec.Note.Some || dec.Tag != "" || dec.Nums.State != F5JsonPresentMissing {
		t.Fatalf("unexpected decoded defaults: %+v", dec)
	}
	// Omitting required non-OmitIfMissing field "id" MUST fail.
	if err := json.Unmarshal([]byte(` + "`{}`" + `), &dec); err == nil {
		t.Fatal("expected error when required field id is missing")
	}

	// Non-Unit Repeat whose Body has same TypeKind (Int64) MUST still trap F5-BOUND if MaxIters hits without Break.
	if got := RepeatExhaustNonunit(true); got != 42 {
		t.Fatalf("RepeatExhaustNonunit(true) got %d, want 42", got)
	}
	if _, err := TryRepeatExhaustNonunit(false); err == nil || !strings.Contains(err.Error(), "F5-BOUND") {
		t.Fatalf("RepeatExhaustNonunit(false) expected F5-BOUND trap, got %v", err)
	}
}
`
		runGeneratedModuleOffline(t, "omitjson", out.Code, driver)
	})
}

func TestEmitGoReworkP2TicketsBudgetAndP3SupervisorChoice(t *testing.T) {
	t.Run("p2_pending_tickets_restore_bound_and_maxcalls", func(t *testing.T) {
		sp := testSpan("p2tickets.fari", 10, 1)
		p := ir.NewProgram("p2tickets")
		p.Effects = []ir.EffectDecl{
			{
				Name: "job_api", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
				RequiredCapability: "jobs.run", MaxCalls: 16, MaxRequestBytes: 256, MaxResultBytes: 256, DeadlineMS: 500,
				Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
			},
		}
		p.Functions = []ir.FuncDecl{
			{
				Name: "sm_init", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}}, Return: ir.TInt64(),
				Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
			},
			{
				Name: "sm_step", Effects: ir.NewEffectRow("job_api", string(ir.EffCheckpoint)),
				Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "req", Type: ir.TInt64(), Span: sp}},
				Return: ir.TTuple(ir.TInt64(), ir.TTicket("job_api", ir.TInt64())),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("job_api", ir.TInt64()), Value: &ir.Expr{
							Kind: ir.ExprPerform, Effect: "job_api", Value: ir.EVar("req", ir.TInt64(), sp),
							ContinuationID: "cont_1", Type: ir.TTicket("job_api", ir.TInt64()), Span: sp,
						}, Span: sp},
					},
					Body: &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("req", ir.TInt64(), sp), ir.TInt64(), sp),
						ir.EVar("tk", ir.TTicket("job_api", ir.TInt64()), sp),
					}, Span: sp},
					Span: sp,
				},
				Span: sp,
			},
		}
		p.StateMachine = &ir.StateMachineSpec{
			InitFn: "sm_init", StepFn: "sm_step",
			InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TTicket("job_api", ir.TInt64()),
			Budget:     ir.BudgetSpec{MaxSteps: 8, MaxCalls: 4, MaxPendingTickets: 2, Span: sp},
			Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 2, RequireExactPins: true, Span: sp},
			Continuations: []ir.ContinuationDecl{{
				ID: "cont_1", Name: "cont_1", PendingEffect: "job_api",
				ResumeParam: "v", ResumeType: ir.TInt64(), Body: ir.EVar("v", ir.TInt64(), sp), Span: sp,
			}},
			Span: sp,
		}
		out, err := emitgo.Emit(p, emitgo.Options{Package: "p2tickets", Target: caps.TargetGoApp})
		if err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
		assertStdlibOnlyAndGofmt(t, out)

		driver := `package p2tickets

import (
	"context"
	"testing"
)

func TestPendingTicketsRestoreBoundAndCalls(t *testing.T) {
	handlers := &F5EffectHandlers{
		OnJobApi: func(ctx context.Context, req int64) (int64, error) { return req * 10, nil },
	}
	m, err := InitStateMachine(0, F5Limits{MaxSteps: 6, MaxCalls: 3, MaxPendingTickets: 2}, handlers)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	out1, err := m.Step(1, nil)
	if err != nil {
		t.Fatalf("Step 1 failed: %v", err)
	}
	if len(out1.PendingTickets) != 1 || out1.PendingTickets[0].ID != "tk_1" {
		t.Fatalf("unexpected step 1 tickets: %+v", out1.PendingTickets)
	}
	ck, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}

	m2, err := RestoreStateMachine(ck, nil, handlers)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()

	out2, err := m2.Step(2, nil)
	if err != nil {
		t.Fatalf("Step 2 after restore failed: %v", err)
	}
	if len(out2.PendingTickets) != 2 || out2.PendingTickets[0].ID != "tk_1" || out2.PendingTickets[1].ID != "tk_2" {
		t.Fatalf("expected [tk_1 tk_2] preserved without wipe/collision, got %+v", out2.PendingTickets)
	}

	// Step 3 produces tk_3 exceeding PendingTicketsBound=2 post-step -> MUST fail!
	if _, err := m2.Step(3, nil); err == nil {
		t.Fatal("expected Step 3 to fail PendingTicketsBound post-step check")
	}
}
`
		runGeneratedModuleOffline(t, "p2tickets", out.Code, driver)
	})

	t.Run("p2_sync_max_calls_budget_enforced", func(t *testing.T) {
		sp := testSpan("p2calls.fari", 10, 1)
		p := ir.NewProgram("p2calls")
		p.Effects = []ir.EffectDecl{
			{
				Name: "api", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
				RequiredCapability: "api.call", MaxCalls: 16, MaxRequestBytes: 256, MaxResultBytes: 256, DeadlineMS: 500,
				Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
			},
		}
		p.Functions = []ir.FuncDecl{
			{Name: "sm_init", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}}, Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp},
			{
				Name: "sm_step", Effects: ir.NewEffectRow("api", string(ir.EffCheckpoint)),
				Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "req", Type: ir.TInt64(), Span: sp}},
				Return: ir.TTuple(ir.TInt64(), ir.TInt64()),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "v", Type: ir.TInt64(), Value: &ir.Expr{
							Kind: ir.ExprPerform, Effect: "api", Value: ir.EVar("req", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
						}, Span: sp},
					},
					Body: &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("v", ir.TInt64(), sp), ir.TInt64(), sp),
						ir.EVar("v", ir.TInt64(), sp),
					}, Span: sp},
					Span: sp,
				},
				Span: sp,
			},
		}
		p.StateMachine = &ir.StateMachineSpec{
			InitFn: "sm_init", StepFn: "sm_step",
			InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TInt64(),
			Budget:     ir.BudgetSpec{MaxSteps: 8, MaxCalls: 2, Span: sp},
			Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), RequireExactPins: true, Span: sp},
			Span:       sp,
		}
		out, err := emitgo.Emit(p, emitgo.Options{Package: "p2calls", Target: caps.TargetGoApp})
		if err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
		driver := `package p2calls

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
)

func TestStateMachineMaxCallsBudget(t *testing.T) {
	var hostCalls atomic.Int64
	handlers := &F5EffectHandlers{
		OnApi: func(ctx context.Context, req int64) (int64, error) {
			hostCalls.Add(1)
			return req + 1, nil
		},
	}
	m, err := InitStateMachine(0, F5Limits{MaxSteps: 8, MaxCalls: 2}, handlers)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Bare live Step on inline value-consuming sync effect MUST fail closed with 0 host calls and rollback RemainingCalls.
	if _, err := m.Step(10, nil); err == nil {
		t.Fatal("expected bare Step with inline value-consuming sync effect to fail closed")
	}
	if hostCalls.Load() != 0 || m.Budget.RemainingCalls != 2 {
		t.Fatalf("bare Step leaked calls or budget: hostCalls=%d remCalls=%d", hostCalls.Load(), m.Budget.RemainingCalls)
	}

	obs1 := []F5RecordedEvent{{Kind: "effect_result", Effect: "api", Response: json.RawMessage("11")}}
	if _, err := m.StepWithObservations(10, nil, obs1); err != nil || m.Budget.RemainingCalls != 1 {
		t.Fatalf("step 1 got (%d, %v)", m.Budget.RemainingCalls, err)
	}
	ck, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	m2, err := RestoreStateMachine(ck, nil, handlers)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()

	obs2 := []F5RecordedEvent{{Kind: "effect_result", Effect: "api", Response: json.RawMessage("21")}}
	if _, err := m2.StepWithObservations(20, nil, obs2); err != nil || m2.Budget.RemainingCalls != 0 {
		t.Fatalf("step 2 after restore got (%d, %v)", m2.Budget.RemainingCalls, err)
	}
	obs3 := []F5RecordedEvent{{Kind: "effect_result", Effect: "api", Response: json.RawMessage("31")}}
	if _, err := m2.StepWithObservations(30, nil, obs3); err == nil {
		t.Fatal("expected step 3 to fail when RemainingCalls reached 0")
	}
	if hostCalls.Load() != 0 {
		t.Fatalf("expected 0 live host calls during StepWithObservations, got %d", hostCalls.Load())
	}
}
`
		runGeneratedModuleOffline(t, "p2calls", out.Code, driver)
	})

	t.Run("p3_one_for_all_epoch_guard_and_choice_actor_payload", func(t *testing.T) {
		sp := testSpan("p3rework.fari", 10, 1)
		p := ir.NewProgram("p3rework")
		msgT := ir.TChoice("",
			ir.VariantDecl{Name: "Add", Tag: 1, Fields: []ir.FieldDecl{{Name: "delta", Type: ir.TInt64(), Span: sp}}, Span: sp},
			ir.VariantDecl{Name: "Crash", Tag: 2, Span: sp},
			ir.VariantDecl{Name: "Get", Tag: 3, Span: sp},
		)
		p.Types = []ir.TypeDecl{{Name: "Cmd", Export: true, Body: msgT, Span: sp}}
		p.Effects = []ir.EffectDecl{
			{Name: "gate", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(), RequiredCapability: "test.gate", MaxCalls: 32, MaxRequestBytes: 256, MaxResultBytes: 256, DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp},
		}
		mkResp := func(stExpr *ir.Expr, repExpr *ir.Expr) *ir.Expr {
			return &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{stExpr, repExpr}, Span: sp}
		}
		p.Actors = []ir.ActorDecl{
			{
				Name: "choice_worker", Export: true, MailboxLimit: 8, Backpressure: ir.BackpressureReject,
				RestartEpochPin: true, StateType: ir.TInt64(), MessageType: ir.TNamed("Cmd"), ReplyType: ir.TInt64(),
				Budget:  ir.BudgetSpec{MaxSteps: 64, Span: sp},
				Effects: ir.NewEffectRow("gate", string(ir.EffAwait)), InitExpr: ir.EInt(0, ir.TInt64(), sp),
				Handlers: []ir.ActorHandler{
					{
						Name: "add", MessageName: "Add", ParamName: "amt", ParamType: ir.TInt64(),
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{Kind: ir.StmtLet, Name: "next", Type: ir.TInt64(), Value: ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("amt", ir.TInt64(), sp), ir.TInt64(), sp), Span: sp},
							},
							Body: mkResp(ir.EVar("next", ir.TInt64(), sp), ir.EVar("next", ir.TInt64(), sp)),
							Span: sp,
						},
						Span: sp,
					},
					{
						Name: "crash", MessageName: "Crash", ParamName: "u", ParamType: ir.TUnit(),
						Effects: ir.NewEffectRow("gate", string(ir.EffAwait)),
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{Kind: ir.StmtLet, Name: "z", Type: ir.TInt64(), Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "gate", Value: ir.EInt(1, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
							},
							Body: mkResp(ir.EBinary(ir.OpDiv, ir.EInt(1, ir.TInt64(), sp), ir.EVar("z", ir.TInt64(), sp), ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp)),
							Span: sp,
						},
						Span: sp,
					},
					{
						Name: "get", MessageName: "Get", ParamName: "u", ParamType: ir.TUnit(),
						Body: mkResp(ir.EVar("state", ir.TInt64(), sp), ir.EVar("state", ir.TInt64(), sp)),
						Span: sp,
					},
				},
				Span: sp,
			},
		}
		p.Supervisors = []ir.SupervisorSpec{
			{
				Name: "ofa", Export: true, Strategy: ir.SuperviseOneForAll,
				MaxRestarts: 1, WindowMS: 5000, EpochIncrementOnRestart: true, OnExhausted: "escalate",
				Children: []ir.SupervisedChildSpec{
					{Name: "alpha", Actor: "choice_worker", Restart: ir.RestartPermanent, ShutdownDeadlineMS: 500, BudgetShare: ir.BudgetSpec{MaxSteps: 32, Span: sp}, Span: sp},
					{Name: "beta", Actor: "choice_worker", Restart: ir.RestartPermanent, ShutdownDeadlineMS: 500, BudgetShare: ir.BudgetSpec{MaxSteps: 32, Span: sp}, Span: sp},
				},
				Span: sp,
			},
		}
		out, err := emitgo.Emit(p, emitgo.Options{Package: "p3rework", Target: caps.TargetGoApp})
		if err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
		assertStdlibOnlyAndGofmt(t, out)

		driver := `package p3rework

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestChoiceActorAndOneForAllEpochGuard(t *testing.T) {
	ctx := context.Background()
	var callNum atomic.Int32
	host := &F5EffectHandlers{
		OnGate: func(c context.Context, req int64) (int64, error) {
			if callNum.Add(1) == 1 {
				// First call (beta) blocks until OneForAll cancels it, then returns 0 so old beta exits with div-by-0 panic!
				<-c.Done()
				return 0, nil
			}
			// Second call (alpha) returns 0 immediately to trigger the first crash!
			return 0, nil
		},
	}

	sup := StartOfaSupervisor(ctx, host)
	defer sup.Stop()

	a := sup.Child_Alpha()
	b := sup.Child_Beta()
	got, err := a.Ask(ctx, Cmd{Tag: "Add", Add: &Cmd_AddData{Delta: 17}})
	if err != nil || got != 17 {
		t.Fatalf("Choice single-field Add got (%d, %v), want 17", got, err)
	}
	got2, err := a.Ask(ctx, Cmd{Tag: "Get"})
	if err != nil || got2 != 17 {
		t.Fatalf("Choice Get got (%d, %v), want 17", got2, err)
	}

	// Park beta in OnGate call #1.
	go func() { _, _ = b.Ask(ctx, Cmd{Tag: "Crash"}) }()
	time.Sleep(30 * time.Millisecond)

	// Trigger alpha crash in OnGate call #2 -> OneForAll restarts both -> old beta exits with div-by-0 panic in old epoch 1!
	_, _ = a.Ask(ctx, Cmd{Tag: "Crash"})
	time.Sleep(100 * time.Millisecond)

	if sup.IsExhausted() {
		t.Fatalf("superseded sibling exit caused false exhaustion (RestartCount=%d, Epoch=%d)", sup.RestartCount(), sup.CurrentEpoch())
	}
	if sup.CurrentEpoch() != 2 || sup.RestartCount() != 1 {
		t.Fatalf("expected exactly 1 restart to epoch 2, got Epoch=%d RestartCount=%d", sup.CurrentEpoch(), sup.RestartCount())
	}
	// New epoch children work cleanly.
	a2 := sup.Child_Alpha()
	got3, err := a2.Ask(ctx, Cmd{Tag: "Add", Add: &Cmd_AddData{Delta: 5}})
	if err != nil || got3 != 5 {
		t.Fatalf("restarted alpha got (%d, %v), want 5", got3, err)
	}
}
`
		runGeneratedModuleOffline(t, "p3rework", out.Code, driver)
	})
}

func TestEmitGoPayloadedChoiceStructTagAndVet(t *testing.T) {
	sp := testSpan("choicetag.fari", 10, 1)
	p := ir.NewProgram("choicetag")
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "Reset", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Retry", Tag: 2, Fields: []ir.FieldDecl{{Name: "count", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "Dispatch", Tag: 3, Fields: []ir.FieldDecl{
			{Name: "target", Type: ir.TUtf8(1, 64), Span: sp},
			{Name: "priority", Type: ir.TUInt8(), Span: sp},
			{Name: "tag", Type: ir.TUtf8(0, 32), JsonName: "custom_tag", Span: sp},
		}, Span: sp},
	)
	p.Types = []ir.TypeDecl{
		{Name: "ActionEvent", Export: true, Body: evT, Span: sp},
	}
	p.Functions = []ir.FuncDecl{
		{
			Name: "round_trip_action", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TNamed("ActionEvent"), Span: sp}},
			Return: ir.TNamed("ActionEvent"),
			Body:   ir.EVar("a", ir.TNamed("ActionEvent"), sp),
			Span:   sp,
		},
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "choicetag", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	codeStr := string(out.Code)
	if strings.Contains(codeStr, `",omitempty"`) {
		t.Fatalf("generated code contains malformed stray-quote struct tag:\n%s", codeStr)
	}
	for _, wantTag := range []string{"`json:\"retry,omitempty\"`", "`json:\"dispatch,omitempty\"`"} {
		if !strings.Contains(codeStr, wantTag) {
			t.Fatalf("expected valid Choice struct tag %s in generated code:\n%s", wantTag, codeStr)
		}
	}

	// Verify every struct tag across the entire generated AST is strictly well-formed.
	fset := token.NewFileSet()
	fileAST, err := parser.ParseFile(fset, "choicetag.go", out.Code, 0)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}
	ast.Inspect(fileAST, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		for _, fld := range st.Fields.List {
			if fld.Tag == nil {
				continue
			}
			rawTag, err := strconv.Unquote(fld.Tag.Value)
			if err != nil {
				t.Fatalf("invalid Go literal struct tag %s: %v", fld.Tag.Value, err)
			}
			// reflect.StructTag.Lookup returns ("", false) ONLY on missing or malformed tag syntax.
			if strings.Contains(rawTag, "json:") {
				if val, ok := reflect.StructTag(rawTag).Lookup("json"); !ok || val == "" {
					t.Fatalf("malformed json struct tag %q in emitted code", rawTag)
				}
			}
		}
		return true
	})

	// Materialize standalone module and explicitly run offline `go vet` BEFORE `go test -race`.
	driver := `package choicetag

import (
	"encoding/json"
	"testing"
)

func TestChoiceJSONRoundtrip(t *testing.T) {
	cases := []ActionEvent{
		{Tag: "Reset"},
		{Tag: "Retry", Retry: &ActionEvent_RetryData{Count: 3}},
		{Tag: "Dispatch", Dispatch: &ActionEvent_DispatchData{Target: "svc-alpha", Priority: 7, Tag: "urgent"}},
	}
	for _, want := range cases {
		raw, err := json.Marshal(want)
		if err != nil {
			t.Fatalf("Marshal(%+v): %v", want, err)
		}
		var got ActionEvent
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("Unmarshal(%s): %v", string(raw), err)
		}
		if got.Tag != want.Tag {
			t.Fatalf("tag mismatch: got %q, want %q", got.Tag, want.Tag)
		}
		if want.Retry != nil && (got.Retry == nil || got.Retry.Count != want.Retry.Count) {
			t.Fatalf("Retry payload mismatch: got %+v, want %+v", got.Retry, want.Retry)
		}
		if want.Dispatch != nil && (got.Dispatch == nil || got.Dispatch.Target != want.Dispatch.Target || got.Dispatch.Priority != want.Dispatch.Priority || got.Dispatch.Tag != want.Dispatch.Tag) {
			t.Fatalf("Dispatch payload mismatch: got %+v, want %+v", got.Dispatch, want.Dispatch)
		}
		echoed := RoundTripAction(got)
		if echoed.Tag != want.Tag {
			t.Fatalf("RoundTripAction tag mismatch: got %q, want %q", echoed.Tag, want.Tag)
		}
	}

	var bogus ActionEvent
	if err := json.Unmarshal([]byte(` + "`{\"tag\":\"Bogus\"}`" + `), &bogus); err == nil {
		t.Fatal("expected bogus Choice tag decode to fail")
	}
}
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/choicetagtest\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	pkgDir := filepath.Join(dir, "choicetag")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir pkgDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "choicetag.go"), out.Code, 0o600); err != nil {
		t.Fatalf("write choicetag.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "choicetag_driver_test.go"), []byte(driver), 0o600); err != nil {
		t.Fatalf("write driver test: %v", err)
	}

	vetCmd := exec.Command("go", "vet", "./...")
	vetCmd.Dir = dir
	vetCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if vetOut, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet on generated Choice package failed: %v\n%s\n--- source ---\n%s", err, string(vetOut), codeStr)
	}

	testCmd := exec.Command("go", "test", "-v", "-race", "-count=1", "./...")
	testCmd.Dir = dir
	testCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if testOut, err := testCmd.CombinedOutput(); err != nil {
		t.Fatalf("go test on generated Choice package failed: %v\n%s", err, string(testOut))
	}
}

func TestEmitGoTicketValueCopyDelayedAwaitRace(t *testing.T) {
	sp := testSpan("tkrace.fari", 10, 1)
	p := ir.NewProgram("tkrace")
	resT := ir.TRecord("",
		ir.FieldDecl{Name: "code", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "note", Type: ir.TUtf8(0, 64), Span: sp},
	)
	p.Types = []ir.TypeDecl{
		{Name: "JobResult", Export: true, Body: resT, Span: sp},
	}
	p.Effects = []ir.EffectDecl{
		{
			Name: "job_api", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TNamed("JobResult"),
			RequiredCapability: "jobs.run", MaxCalls: 16, MaxRequestBytes: 256, MaxResultBytes: 512, DeadlineMS: 500,
			Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}}, Return: ir.TInt64(),
			Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Effects: ir.NewEffectRow("job_api", string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "req", Type: ir.TInt64(), Span: sp}},
			Return: ir.TTuple(ir.TInt64(), ir.TTicket("job_api", ir.TNamed("JobResult"))),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("job_api", ir.TNamed("JobResult")), Value: &ir.Expr{
						Kind: ir.ExprPerform, Effect: "job_api", Value: ir.EVar("req", ir.TInt64(), sp),
						ContinuationID: "cont_job", Type: ir.TTicket("job_api", ir.TNamed("JobResult")), Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "tk_copy", Type: ir.TTicket("job_api", ir.TNamed("JobResult")), Value: ir.EVar("tk", ir.TTicket("job_api", ir.TNamed("JobResult")), sp), Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{
					ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
					ir.EVar("tk_copy", ir.TTicket("job_api", ir.TNamed("JobResult")), sp),
				}, Span: sp},
				Span: sp,
			},
			Span: sp,
		},
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TTicket("job_api", ir.TNamed("JobResult")),
		Budget:     ir.BudgetSpec{MaxSteps: 8, MaxCalls: 8, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{{
			ID: "cont_job", Name: "cont_job", PendingEffect: "job_api",
			ResumeParam: "v", ResumeType: ir.TNamed("JobResult"), Body: ir.EVar("v", ir.TNamed("JobResult"), sp), Span: sp,
		}},
		Span: sp,
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "tkrace", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package tkrace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTicketValueCopyDelayedAwaitPreservesPayloadAndError(t *testing.T) {
	handlers := &F5EffectHandlers{
		OnJobApi: func(ctx context.Context, req int64) (JobResult, error) {
			// Delay completion so target = _tk_N and caller value copies execute
			// BEFORE the goroutine finishes writing completion state.
			time.Sleep(18 * time.Millisecond)
			if req < 0 {
				return JobResult{}, errors.New("delayed-boom")
			}
			return JobResult{Code: req*100 + 7, Note: fmt.Sprintf("ok-%d", req)}, nil
		},
	}

	m, err := InitStateMachine(0, F5Limits{MaxSteps: 8, MaxCalls: 8, MaxPendingTickets: 4}, handlers)
	if err != nil {
		t.Fatalf("InitStateMachine: %v", err)
	}
	defer m.Close()

	// 1. Delayed non-zero payload case across multiple value copies + concurrent Await().
	out1, err := m.Step(42, nil)
	if err != nil {
		t.Fatalf("Step(42): %v", err)
	}
	target := out1.Reply
	copyA := target
	copyB := copyA
	if target.ID != "tk_1" || target.Effect != "job_api" {
		t.Fatalf("unexpected ticket metadata: %+v", target)
	}

	type awaitOutcome struct {
		res JobResult
		err error
	}
	results := make(chan awaitOutcome, 3)
	var wg sync.WaitGroup
	for _, tk := range []F5Ticket[JobResult]{target, copyA, copyB} {
		tk := tk
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := tk.Await()
			results <- awaitOutcome{res: r, err: e}
		}()
	}
	wg.Wait()
	close(results)

	for item := range results {
		if item.err != nil {
			t.Fatalf("expected nil error on delayed payload, got %v", item.err)
		}
		if item.res.Code != 4207 || item.res.Note != "ok-42" {
			t.Fatalf("lost or corrupted ticket payload on value copy: got %+v, want {Code:4207 Note:ok-42}", item.res)
		}
	}

	// Re-awaiting already-completed copy remains deterministic.
	again, err := copyB.Await()
	if err != nil || again.Code != 4207 || again.Note != "ok-42" {
		t.Fatalf("re-Await mismatch: (%+v, %v)", again, err)
	}

	// 2. Delayed error case across value copy preserves exact error (no lost error).
	outErr, err := m.Step(-5, nil)
	if err != nil {
		t.Fatalf("Step(-5): %v", err)
	}
	errCopy := outErr.Reply
	gotVal, gotErr := errCopy.Await()
	if gotErr == nil || !strings.Contains(gotErr.Error(), "delayed-boom") {
		t.Fatalf("expected delayed-boom error on value copy, got val=%+v err=%v", gotVal, gotErr)
	}
	if gotVal != (JobResult{}) {
		t.Fatalf("expected zero payload on error, got %+v", gotVal)
	}
	gotVal2, gotErr2 := outErr.Reply.Await()
	if gotErr2 == nil || !strings.Contains(gotErr2.Error(), "delayed-boom") || gotVal2 != (JobResult{}) {
		t.Fatalf("original ticket error mismatch: val=%+v err=%v", gotVal2, gotErr2)
	}
}
`

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/tkracetest\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	pkgDir := filepath.Join(dir, "tkrace")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir pkgDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "tkrace.go"), out.Code, 0o600); err != nil {
		t.Fatalf("write tkrace.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "tkrace_driver_test.go"), []byte(driver), 0o600); err != nil {
		t.Fatalf("write driver test: %v", err)
	}

	vetCmd := exec.Command("go", "vet", "./...")
	vetCmd.Dir = dir
	vetCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if vetOut, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet on generated ticket package failed: %v\n%s\n--- source ---\n%s", err, string(vetOut), string(out.Code))
	}

	testCmd := exec.Command("go", "test", "-v", "-race", "-count=1", "./...")
	testCmd.Dir = dir
	testCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if testOut, err := testCmd.CombinedOutput(); err != nil {
		t.Fatalf("go test -race on generated ticket package failed: %v\n%s", err, string(testOut))
	}
}
