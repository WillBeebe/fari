package ir_test

import (
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestSoundnessValidOpsAndOrchestration(t *testing.T) {
	sp := spanAt("valid_soundness.fari", 10, 1)
	p := ir.NewProgram("valid_soundness")
	p.Profile.AllowFloat64 = true

	nodeT := ir.TRecord("Node", ir.FieldDecl{Name: "v", Type: ir.TInt64(), Span: sp})
	arenaT := ir.TArena("nodes", ir.TNamed("Node"), 16)
	refT := ir.TRef("nodes", ir.TNamed("Node"))
	seqI64 := ir.TSeq(ir.TInt64(), 0, 16)
	mapSI := ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 16)
	setI := ir.TSet(ir.TInt64(), 16)
	qI := ir.TQueue(ir.TInt64(), 16)
	pqI := ir.TPQueue(ir.TUtf8(1, 16), ir.TUInt32(), ir.OrderAsc, 16)
	clIncT := ir.TClosure("inc", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, false)
	clPredT := ir.TClosure("pos", []*ir.Type{ir.TInt64()}, ir.TBool(), nil, 0, false)
	actorRefT := ir.TActorRef("worker", ir.TUtf8(1, 32), ir.TInt64())
	tkT := ir.TTicket("ping", ir.TInt64())

	p.Types = []ir.TypeDecl{
		{Name: "Node", Export: true, Body: nodeT, Span: sp},
	}
	p.Effects = []ir.EffectDecl{
		{
			Name: "ping", Kind: ir.EffAwait, RequestType: ir.TUtf8(1, 32), ResultType: ir.TInt64(),
			RequiredCapability: "net.ping", MaxCalls: 4, MaxRequestBytes: 64, MaxResultBytes: 64,
			DeadlineMS: 1000, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
		{
			Name: "undo_ping", Kind: ir.EffCompensate, RequestType: ir.TUtf8(1, 32), ResultType: ir.TUnit(),
			RequiredCapability: "net.undo", MaxCalls: 4, MaxRequestBytes: 64, MaxResultBytes: 64,
			DeadlineMS: 1000, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	p.Actors = []ir.ActorDecl{
		{
			Name: "worker", StateType: ir.TInt64(), InitExpr: ir.EInt(0, ir.TInt64(), sp),
			MessageType: ir.TUtf8(1, 32), ReplyType: ir.TInt64(),
			MailboxLimit: 8, Backpressure: ir.BackpressureReject,
			Budget: ir.BudgetSpec{MaxSteps: 64, Span: sp}, Span: sp,
		},
	}

	p.Functions = []ir.FuncDecl{
		{
			Name:   "id_i64",
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(),
			Body:   ir.EVar("x", ir.TInt64(), sp),
			Span:   sp,
		},
		{
			Name: "collections_and_data_ok",
			Params: []ir.ParamDecl{
				{Name: "s", Type: seqI64, Span: sp},
				{Name: "m", Type: mapSI, Span: sp},
				{Name: "st", Type: setI, Span: sp},
				{Name: "q", Type: qI, Span: sp},
				{Name: "pq", Type: pqI, Span: sp},
				{Name: "ar", Type: arenaT, Span: sp},
				{Name: "rf", Type: refT, Span: sp},
				{Name: "js", Type: ir.TJsonValue(8, 64), Span: sp},
				{Name: "ts", Type: ir.TTimestamp(ir.TimeMS), Span: sp},
				{Name: "dur", Type: ir.TDuration(ir.TimeMS), Span: sp},
				{Name: "raw", Type: ir.TBytes(0, 32), Span: sp},
			},
			Return: ir.TUInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "m0", Type: mapSI, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 8, Type: mapSI, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "st0", Type: setI, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetNew, Capacity: 8, Type: setI, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q0", Type: qI, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueNew, Capacity: 8, Type: qI, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq0", Type: pqI, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 8, Type: pqI, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ar0", Type: arenaT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaNew, Capacity: 8, Type: arenaT, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "inc", Type: clIncT, Value: &ir.Expr{
						Kind: ir.ExprMakeClosure, ClosureTag: "inc",
						Params: []ir.ParamDecl{{Name: "v", Type: ir.TInt64(), Span: sp}},
						Body:   ir.EBinary(ir.OpAdd, ir.EVar("v", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
						Type:   clIncT, Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "pred", Type: clPredT, Value: &ir.Expr{
						Kind: ir.ExprMakeClosure, ClosureTag: "pos",
						Params: []ir.ParamDecl{{Name: "v", Type: ir.TInt64(), Span: sp}},
						Body:   ir.EBinary(ir.OpGt, ir.EVar("v", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
						Type:   clPredT, Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "mapped", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap, Target: ir.EVar("s", seqI64, sp), Closure: ir.EVar("inc", clIncT, sp), Type: seqI64, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "filt", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter, Target: ir.EVar("mapped", seqI64, sp), Closure: ir.EVar("pred", clPredT, sp), Type: seqI64, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sorted", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("filt", seqI64, sp), SortOrder: ir.OrderAsc, Type: seqI64, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "called", Type: ir.TInt64(), Value: &ir.Expr{Kind: ir.ExprCallClosure, Target: ir.EVar("inc", clIncT, sp), Args: []*ir.Expr{ir.EInt(5, ir.TInt64(), sp)}, Type: ir.TInt64(), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "m1", Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 17), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m", mapSI, sp), Args: []*ir.Expr{ir.EStr("k", 16, sp), ir.EVar("called", ir.TInt64(), sp)}, Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 17), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "m1c", Type: ir.TResult(mapSI, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m", mapSI, sp), Args: []*ir.Expr{ir.EStr("k2", 16, sp), ir.EVar("called", ir.TInt64(), sp)}, Type: ir.TResult(mapSI, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "st1", Type: ir.TSet(ir.TInt64(), 17), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("st", setI, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TSet(ir.TInt64(), 17), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q1", Type: ir.TQueue(ir.TInt64(), 17), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q", qI, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TQueue(ir.TInt64(), 17), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq1", Type: ir.TPQueue(ir.TUtf8(1, 16), ir.TUInt32(), ir.OrderAsc, 17), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq", pqI, sp), Args: []*ir.Expr{ir.EStr("a", 16, sp), ir.EUInt(1, ir.TUInt32(), sp)}, Type: ir.TPQueue(ir.TUtf8(1, 16), ir.TUInt32(), ir.OrderAsc, 17), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "gotten", Type: ir.TOption(ir.TNamed("Node")), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaGet, Target: ir.EVar("ar", arenaT, sp), Args: []*ir.Expr{ir.EVar("rf", refT, sp)}, Type: ir.TOption(ir.TNamed("Node")), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "hex", Type: ir.TUtf8(0, 64), Value: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexEncode, Target: ir.EVar("raw", ir.TBytes(0, 32), sp), Type: ir.TUtf8(0, 64), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "jpres", Type: ir.TJsonPresence(ir.TJsonValue(8, 64)), Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("js", ir.TJsonValue(8, 64), sp), Field: "id", Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "d2", Type: ir.TDuration(ir.TimeMS), Value: &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationMul, Args: []*ir.Expr{ir.EVar("dur", ir.TDuration(ir.TimeMS), sp), ir.EInt(2, ir.TInt64(), sp)}, Type: ir.TDuration(ir.TimeMS), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ts2", Type: ir.TTimestamp(ir.TimeMS), Value: &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeAdd, Args: []*ir.Expr{ir.EVar("ts", ir.TTimestamp(ir.TimeMS), sp), ir.EVar("d2", ir.TDuration(ir.TimeMS), sp)}, Type: ir.TTimestamp(ir.TimeMS), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "casted", Type: ir.TUInt64(), Value: &ir.Expr{Kind: ir.ExprCast, Value: ir.EInt(7, ir.TInt64(), sp), Type: ir.TUInt64(), Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: ir.EVar("sorted", seqI64, sp), Type: ir.TUInt64(), Span: sp},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "orchestration_ok",
			Effects: ir.NewEffectRow("ping", "undo_ping", string(ir.EffSpawn), string(ir.EffSend), string(ir.EffAwait), string(ir.EffClock), string(ir.EffCompensate), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{
				{Name: "tk", Type: tkT, Span: sp},
				{Name: "dur", Type: ir.TDuration(ir.TimeMS), Span: sp},
			},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "ref", Type: actorRefT, Value: &ir.Expr{Kind: ir.ExprSpawn, Actor: "worker", Init: ir.EInt(1, ir.TInt64(), sp), Type: actorRefT, Span: sp}, Span: sp},
					{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprSend, Target: ir.EVar("ref", actorRefT, sp), Value: ir.EStr("hi", 32, sp), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ans", Type: ir.TInt64(), Value: &ir.Expr{Kind: ir.ExprAsk, Target: ir.EVar("ref", actorRefT, sp), Value: ir.EStr("q", 32, sp), Type: ir.TInt64(), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rec", Type: ir.TResult(ir.TInt64(), ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprReconcile, Target: ir.EVar("tk", tkT, sp), Value: ir.EStr("op-1", 32, sp), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ckpt", Type: ir.TBytes(0, 128), Value: &ir.Expr{Kind: ir.ExprCheckpoint, Value: ir.EVar("ans", ir.TInt64(), sp), Type: ir.TBytes(0, 128), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rest", Type: ir.TInt64(), Value: &ir.Expr{Kind: ir.ExprRestore, Value: ir.EVar("ckpt", ir.TBytes(0, 128), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
					{Kind: ir.StmtDeferCompensate, Compensator: "undo_ping", Value: ir.EStr("op-1", 32, sp), Span: sp},
				},
				Body: &ir.Expr{
					Kind:  ir.ExprDeadline,
					Value: ir.EVar("dur", ir.TDuration(ir.TimeMS), sp),
					Body: &ir.Expr{
						Kind:        ir.ExprCompensate,
						Compensator: "undo_ping",
						CompArg:     ir.EStr("op-2", 32, sp),
						Value:       ir.EVar("rest", ir.TInt64(), sp),
						Span:        sp,
					},
					Else: ir.EInt(0, ir.TInt64(), sp),
					Span: sp,
				},
				Span: sp,
			},
			Span: sp,
		},
	}

	res, diags := ir.Verify(p)
	if !res.Valid || diags.HasErrors() {
		t.Fatalf("expected valid soundness fixture to pass, got: %v", diags)
	}
}

func TestSoundnessNegativeCollectionAndConstructorOps(t *testing.T) {
	sp := spanAt("bad_coll.fari", 15, 3)
	seqI := ir.TSeq(ir.TInt64(), 0, 8)
	seqU := ir.TSeq(ir.TUtf8(1, 16), 0, 8)
	mapSI := ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8)
	setI := ir.TSet(ir.TInt64(), 8)
	qI := ir.TQueue(ir.TInt64(), 8)
	pqI := ir.TPQueue(ir.TUtf8(1, 16), ir.TUInt32(), ir.OrderAsc, 8)
	arA := ir.TArena("arena_a", ir.TInt64(), 8)
	refB := ir.TRef("arena_b", ir.TInt64())
	clBadPred := ir.TClosure("badp", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 0, false)

	baseParams := []ir.ParamDecl{
		{Name: "s", Type: seqI, Span: sp},
		{Name: "su", Type: seqU, Span: sp},
		{Name: "m", Type: mapSI, Span: sp},
		{Name: "st", Type: setI, Span: sp},
		{Name: "q", Type: qI, Span: sp},
		{Name: "pq", Type: pqI, Span: sp},
		{Name: "ar", Type: arA, Span: sp},
		{Name: "rb", Type: refB, Span: sp},
		{Name: "bp", Type: clBadPred, Span: sp},
	}

	cases := []struct {
		name     string
		ret      *ir.Type
		body     *ir.Expr
		wantCode ir.DiagCode
	}{
		// Exact @ver-3p-2 gen-4 repros:
		{
			name:     "seq_len_on_bool_receiver",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: ir.EBool(true, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "map_new_bool_type_zero_cap",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Type: ir.TBool(), Capacity: 0, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "map_new_valid_type_zero_cap",
			ret:      mapSI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Type: mapSI, Capacity: 0, Span: sp},
			wantCode: ir.ErrBound,
		},
		{
			name:     "map_new_exceeded_cap",
			ret:      mapSI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Type: mapSI, Capacity: 16, Span: sp},
			wantCode: ir.ErrBound,
		},
		{
			name:     "set_new_wrong_kind_seq",
			ret:      seqI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetNew, Type: seqI, Capacity: 4, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "queue_new_wrong_kind_set",
			ret:      setI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueNew, Type: setI, Capacity: 4, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "pqueue_new_wrong_kind_queue",
			ret:      qI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Type: qI, Capacity: 4, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "arena_new_wrong_kind_map",
			ret:      mapSI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaNew, Type: mapSI, Capacity: 4, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "map_new_unexpected_target",
			ret:      mapSI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Target: ir.EBool(true, sp), Type: mapSI, Capacity: 4, Span: sp},
			wantCode: ir.ErrType,
		},
		// Wrong-kind receivers across all collection families:
		{
			name:     "map_len_on_seq_receiver",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapLen, Target: ir.EVar("s", seqI, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "set_len_on_map_receiver",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetLen, Target: ir.EVar("m", mapSI, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "queue_len_on_set_receiver",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueLen, Target: ir.EVar("st", setI, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "pqueue_len_on_queue_receiver",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueLen, Target: ir.EVar("q", qI, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "arena_len_on_pqueue_receiver",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaLen, Target: ir.EVar("pq", pqI, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		// Wrong argument types, counts, and return annotations:
		{
			name:     "seq_get_signed_int_index",
			ret:      ir.TOption(ir.TInt64()),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet, Target: ir.EVar("s", seqI, sp), Args: []*ir.Expr{ir.EInt(0, ir.TInt64(), sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "seq_append_wrong_elem",
			ret:      seqI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: ir.EVar("s", seqI, sp), Args: []*ir.Expr{ir.EBool(true, sp)}, Type: seqI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "seq_concat_wrong_elem_seq",
			ret:      seqI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat, Target: ir.EVar("s", seqI, sp), Args: []*ir.Expr{ir.EVar("su", seqU, sp)}, Type: seqI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "seq_filter_non_bool_predicate",
			ret:      seqI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqFilter, Target: ir.EVar("s", seqI, sp), Closure: ir.EVar("bp", clBadPred, sp), Type: seqI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "seq_reverse_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqReverse, Target: ir.EVar("s", seqI, sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "map_put_wrong_key_type",
			ret:      mapSI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m", mapSI, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp), ir.EInt(2, ir.TInt64(), sp)}, Type: mapSI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "map_put_wrong_val_type",
			ret:      mapSI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m", mapSI, sp), Args: []*ir.Expr{ir.EStr("k", 16, sp), ir.EBool(true, sp)}, Type: mapSI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "map_put_shrunk_max_return",
			ret:      ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 4),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m", mapSI, sp), Args: []*ir.Expr{ir.EStr("k", 16, sp), ir.EInt(2, ir.TInt64(), sp)}, Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 4), Span: sp},
			wantCode: ir.ErrBound,
		},
		{
			name:     "map_put_wrong_return_kind_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m", mapSI, sp), Args: []*ir.Expr{ir.EStr("k", 16, sp), ir.EInt(2, ir.TInt64(), sp)}, Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "map_keys_wrong_return_type",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapKeys, Target: ir.EVar("m", mapSI, sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "set_has_wrong_elem",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetHas, Target: ir.EVar("st", setI, sp), Args: []*ir.Expr{ir.EBool(true, sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "queue_pop_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePop, Target: ir.EVar("q", qI, sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "pqueue_push_missing_priority_arg",
			ret:      pqI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq", pqI, sp), Args: []*ir.Expr{ir.EStr("item", 16, sp)}, Type: pqI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "pqueue_push_wrong_priority_type",
			ret:      pqI,
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq", pqI, sp), Args: []*ir.Expr{ir.EStr("item", 16, sp), ir.EBool(true, sp)}, Type: pqI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "arena_get_wrong_arena_ref",
			ret:      ir.TOption(ir.TInt64()),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaGet, Target: ir.EVar("ar", arA, sp), Args: []*ir.Expr{ir.EVar("rb", refB, sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "arena_alloc_wrong_return_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaAlloc, Target: ir.EVar("ar", arA, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "seq_lit_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 4, Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "seq_lit_wrong_element_type",
			ret:      seqI,
			body:     &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 8, Args: []*ir.Expr{ir.EBool(true, sp)}, Type: seqI, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "seq_lit_capacity_exceeds_type_max",
			ret:      seqI,
			body:     &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 16, Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: seqI, Span: sp},
			wantCode: ir.ErrBound,
		},
		{
			name:     "seq_lit_below_min_bound",
			ret:      ir.TSeq(ir.TInt64(), 2, 8),
			body:     &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 8, Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Type: ir.TSeq(ir.TInt64(), 2, 8), Span: sp},
			wantCode: ir.ErrBound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("bad_coll_" + tc.name)
			p.Functions = []ir.FuncDecl{{
				Name:   "f",
				Params: baseParams,
				Return: tc.ret,
				Body:   tc.body,
				Span:   sp,
			}}
			res, diags := ir.Verify(p)
			if res.Valid || !diags.HasCode(tc.wantCode) {
				t.Fatalf("expected %s for %s, got valid=%v diags=%v", tc.wantCode, tc.name, res.Valid, diags)
			}
		})
	}
}

func TestSoundnessNegativeDataStringBytesRegexJsonTimeOps(t *testing.T) {
	sp := spanAt("bad_data_ops.fari", 22, 1)
	hh := ir.THostHandle("sock")
	jsT := ir.TJsonValue(8, 64)
	tsMS := ir.TTimestamp(ir.TimeMS)
	durMS := ir.TDuration(ir.TimeMS)
	durS := ir.TDuration(ir.TimeS)
	bT := ir.TBytes(0, 32)
	sT := ir.TUtf8(0, 32)

	baseParams := []ir.ParamDecl{
		{Name: "s", Type: sT, Span: sp},
		{Name: "b", Type: bT, Span: sp},
		{Name: "js", Type: jsT, Span: sp},
		{Name: "ts", Type: tsMS, Span: sp},
		{Name: "d", Type: durMS, Span: sp},
		{Name: "ds", Type: durS, Span: sp},
	}

	cases := []struct {
		name     string
		params   []ir.ParamDecl
		ret      *ir.Type
		body     *ir.Expr
		wantCode ir.DiagCode
	}{
		{
			name:     "str_byte_len_on_bool",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Target: ir.EBool(true, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "str_byte_len_extra_arg",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Target: ir.EVar("s", sT, sp), Args: []*ir.Expr{ir.EVar("s", sT, sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "str_from_bytes_wrong_input_utf8",
			ret:      ir.TResult(sT, ir.TUnit()),
			body:     &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrFromBytes, Args: []*ir.Expr{ir.EVar("s", sT, sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "str_from_bytes_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrFromBytes, Args: []*ir.Expr{ir.EVar("b", bT, sp)}, Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "str_to_bytes_annotated_utf8",
			ret:      sT,
			body:     &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrToBytes, Target: ir.EVar("s", sT, sp), Type: sT, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "str_contains_wrong_second_arg",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrContains, Target: ir.EVar("s", sT, sp), Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "bytes_len_on_utf8",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesLen, Target: ir.EVar("s", sT, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "bytes_hex_decode_on_bytes",
			ret:      ir.TResult(bT, ir.TUnit()),
			body:     &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexDecode, Target: ir.EVar("b", bT, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "bytes_hex_decode_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexDecode, Target: ir.EVar("s", sT, sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "regex_match_on_int",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `^a+$`, MaxInputBytes: 32, MaxSteps: 32, Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "regex_find_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexFind, Pattern: `a+`, MaxInputBytes: 32, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("s", sT, sp)}, Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "regex_max_steps_exceeds_profile",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `a+`, MaxInputBytes: 32, MaxSteps: ir.DefaultMaxLoopSteps + 1, Args: []*ir.Expr{ir.EVar("s", sT, sp)}, Span: sp},
			wantCode: ir.ErrBound,
		},
		{
			name:     "json_encode_non_serializable_host_handle",
			params:   []ir.ParamDecl{{Name: "h", Type: hh, Span: sp}},
			ret:      sT,
			body:     &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: ir.EVar("h", hh, sp), Type: sT, Span: sp},
			wantCode: ir.ErrSerializable,
		},
		{
			name:     "json_decode_on_bool",
			ret:      ir.TResult(ir.TInt64(), ir.TUnit()),
			body:     &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EBool(true, sp), Type: ir.TResult(ir.TInt64(), ir.TUnit()), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "json_decode_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("s", sT, sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "json_presence_of_on_bool",
			ret:      ir.TJsonPresence(jsT),
			body:     &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EBool(true, sp), Field: "x", Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "json_presence_of_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("js", jsT, sp), Field: "x", Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "time_unix_millis_on_bool",
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeUnixMillis, Args: []*ir.Expr{ir.EBool(true, sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "time_add_annotated_bool",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeAdd, Args: []*ir.Expr{ir.EVar("ts", tsMS, sp), ir.EVar("d", durMS, sp)}, Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "duration_add_unit_mismatch",
			ret:      durMS,
			body:     &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationAdd, Args: []*ir.Expr{ir.EVar("d", durMS, sp), ir.EVar("ds", durS, sp)}, Span: sp},
			wantCode: ir.ErrUnit,
		},
		{
			name:     "duration_mul_bool_factor",
			ret:      durMS,
			body:     &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationMul, Args: []*ir.Expr{ir.EVar("d", durMS, sp), ir.EBool(true, sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "duration_div_by_zero",
			ret:      durMS,
			body:     &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationDiv, Args: []*ir.Expr{ir.EVar("d", durMS, sp), ir.EInt(0, ir.TInt64(), sp)}, Span: sp},
			wantCode: ir.ErrBound,
		},
		{
			name:     "duration_from_unit_missing_unit",
			ret:      durMS,
			body:     &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationFromUnit, Args: []*ir.Expr{ir.EInt(5, ir.TInt64(), sp)}, Span: sp},
			wantCode: ir.ErrUnit,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("bad_data_" + tc.name)
			params := tc.params
			if params == nil {
				params = baseParams
			}
			p.Functions = []ir.FuncDecl{{
				Name:   "f",
				Params: params,
				Return: tc.ret,
				Body:   tc.body,
				Span:   sp,
			}}
			res, diags := ir.Verify(p)
			if res.Valid || !diags.HasCode(tc.wantCode) {
				t.Fatalf("expected %s for %s, got valid=%v diags=%v", tc.wantCode, tc.name, res.Valid, diags)
			}
		})
	}
}

func TestSoundnessNegativeCoreExprStmtClosureMatchAndSpecs(t *testing.T) {
	sp := spanAt("bad_core.fari", 30, 2)
	allEff := ir.NewEffectRow("eff", string(ir.EffSpawn), string(ir.EffSend), string(ir.EffAwait), string(ir.EffClock), string(ir.EffCompensate), string(ir.EffCheckpoint))
	clI64 := ir.TClosure("c1", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, false)
	tkT := ir.TTicket("eff", ir.TInt64())
	actorRefT := ir.TActorRef("w", ir.TUtf8(1, 32), ir.TInt64())

	t.Run("call_unannotated_wrong_arg_type", func(t *testing.T) {
		p := ir.NewProgram("bad_call_unannot")
		p.Functions = []ir.FuncDecl{
			{Name: "takes_i64", Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}}, Return: ir.TInt64(), Body: ir.EVar("x", ir.TInt64(), sp), Span: sp},
			{
				Name:   "caller",
				Return: ir.TInt64(),
				// Deliberately leave arg.Type == nil to verify verifier uses inferred type!
				Body: ir.ECall("takes_i64", ir.TInt64(), sp, &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBool, BoolVal: true, Span: sp}),
				Span: sp,
			},
		}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for unannotated wrong-type call arg, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("named_alias_linear_double_use", func(t *testing.T) {
		p := ir.NewProgram("bad_alias_linear")
		p.Types = []ir.TypeDecl{{Name: "MyTk", Body: tkT, Span: sp}}
		p.Functions = []ir.FuncDecl{{
			Name:   "f",
			Params: []ir.ParamDecl{{Name: "t", Type: ir.TNamed("MyTk"), Span: sp}},
			Return: ir.TTuple(ir.TNamed("MyTk"), ir.TNamed("MyTk")),
			Body:   &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{ir.EVar("t", ir.TNamed("MyTk"), sp), ir.EVar("t", ir.TNamed("MyTk"), sp)}, Span: sp},
			Span:   sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-use of TypeNamed linear alias, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("closure_captures_nested_host_handle", func(t *testing.T) {
		p := ir.NewProgram("bad_nested_hh")
		boxT := ir.TRecord("Box", ir.FieldDecl{Name: "h", Type: ir.THostHandle("fd"), Span: sp})
		p.Types = []ir.TypeDecl{{Name: "Box", Body: boxT, Span: sp}}
		p.Functions = []ir.FuncDecl{{
			Name:   "f",
			Params: []ir.ParamDecl{{Name: "bx", Type: ir.TNamed("Box"), Span: sp}},
			Return: ir.TClosure("leak", nil, ir.TInt64(), nil, 8, true),
			Body: &ir.Expr{
				Kind: ir.ExprMakeClosure, ClosureTag: "leak", Once: true,
				Captures: []ir.CaptureBinding{{Name: "bx", Type: ir.TNamed("Box"), Value: ir.EVar("bx", ir.TNamed("Box"), sp), Span: sp}},
				Body:     ir.EInt(1, ir.TInt64(), sp),
				Type:     ir.TClosure("leak", nil, ir.TInt64(), nil, 8, true),
				Span:     sp,
			},
			Span: sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrEscape) {
			t.Fatalf("expected F5-ESCAPE for closure capturing nested HostHandle, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("record_and_choice_same_name_never_match", func(t *testing.T) {
		p := ir.NewProgram("bad_rec_choice_same_name")
		recFoo := ir.TRecord("Foo", ir.FieldDecl{Name: "x", Type: ir.TInt64(), Span: sp})
		chFoo := ir.TChoice("Foo", ir.VariantDecl{Name: "A", Tag: 1, Span: sp})
		p.Functions = []ir.FuncDecl{{
			Name:   "f",
			Params: []ir.ParamDecl{{Name: "r", Type: recFoo, Span: sp}},
			Return: chFoo,
			Body:   ir.EVar("r", recFoo, sp),
			Span:   sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE when Record and Choice share name, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	cases := []struct {
		name     string
		allowF64 bool
		effects  ir.EffectRow
		params   []ir.ParamDecl
		ret      *ir.Type
		body     *ir.Expr
		wantCode ir.DiagCode
	}{
		{
			name:     "unary_neg_unsigned",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNeg, Value: ir.EUInt(1, ir.TUInt64(), sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "unary_abs_unsigned",
			ret:      ir.TUInt64(),
			body:     &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpAbs, Value: ir.EUInt(1, ir.TUInt64(), sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "binary_shift_out_of_range",
			ret:      ir.TUInt8(),
			body:     ir.EBinary(ir.OpShl, ir.EUInt(1, ir.TUInt8(), sp), ir.EUInt(8, ir.TUInt8(), sp), ir.TUInt8(), sp),
			wantCode: ir.ErrBound,
		},
		{
			name:     "binary_mod_on_float64",
			allowF64: true,
			ret:      ir.TFloat64(ir.DefaultFloat64Policy()),
			body: ir.EBinary(ir.OpMod,
				&ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 5.0, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: sp},
				&ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 2.0, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: sp},
				ir.TFloat64(ir.DefaultFloat64Policy()), sp),
			wantCode: ir.ErrType,
		},
		{
			name:     "const_int8_overflow",
			ret:      ir.TInt8(),
			body:     ir.EInt(200, ir.TInt8(), sp),
			wantCode: ir.ErrBound,
		},
		{
			name:     "const_uint8_overflow",
			ret:      ir.TUInt8(),
			body:     ir.EUInt(300, ir.TUInt8(), sp),
			wantCode: ir.ErrBound,
		},
		{
			name:     "const_float64_nan_rejected",
			allowF64: true,
			ret:      ir.TFloat64(ir.DefaultFloat64Policy()),
			body:     &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: math.NaN(), Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: sp},
			wantCode: ir.ErrFloat,
		},
		{
			name:     "const_float64_unannotated_disallowed",
			allowF64: false,
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpFloatIsNaN, Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 1.0, Span: sp}, Span: sp},
			wantCode: ir.ErrFloat,
		},
		{
			name:     "const_string_below_min",
			ret:      ir.TUtf8(3, 16),
			body:     &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: "a", Type: ir.TUtf8(3, 16), Span: sp},
			wantCode: ir.ErrBound,
		},
		{
			name:     "const_unknown_kind",
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprConst, ConstKind: "", Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrKind,
		},
		{
			name:     "cast_bool_to_int64_forbidden",
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprCast, Value: ir.EBool(true, sp), Type: ir.TInt64(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "cast_int64_to_host_handle_forbidden",
			ret:      ir.THostHandle("tcp"),
			body:     &ir.Expr{Kind: ir.ExprCast, Value: ir.EInt(1, ir.TInt64(), sp), Type: ir.THostHandle("tcp"), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name: "stmt_let_type_mismatch",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "x", Type: ir.TBool(), Value: ir.EInt(42, ir.TInt64(), sp), Span: sp}},
				Span:  sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "stmt_assign_immutable_var",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "x", Mutable: false, Type: ir.TInt64(), Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
					{Kind: ir.StmtAssign, Name: "x", Value: ir.EInt(2, ir.TInt64(), sp), Span: sp},
				},
				Span: sp,
			},
			wantCode: ir.ErrUse,
		},
		{
			name: "stmt_match_non_exhaustive",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtMatch,
					Expr: ir.EBool(true, sp),
					Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(true, sp)}, Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, Span: sp}},
					Span: sp,
				}},
				Span: sp,
			},
			wantCode: ir.ErrCover,
		},
		{
			name: "stmt_break_outside_repeat",
			ret:  ir.TUnit(),
			body: &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtBreak, Span: sp}},
				Span:  sp,
			},
			wantCode: ir.ErrScope,
		},
		{
			name: "expr_let_typeargs_mismatch_with_body",
			ret:  ir.TBool(),
			body: &ir.Expr{
				Kind: ir.ExprLet, Name: "x",
				TypeArgs: []*ir.Type{ir.TBool()},
				Value:    ir.EInt(42, ir.TInt64(), sp),
				Body:     ir.EVar("x", ir.TBool(), sp),
				Span:     sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name:   "fold_break_wrong_acc_type",
			params: []ir.ParamDecl{{Name: "xs", Type: ir.TSeq(ir.TInt64(), 0, 4), Span: sp}},
			ret:    ir.TInt64(),
			body: &ir.Expr{
				Kind: ir.ExprFold, Target: ir.EVar("xs", ir.TSeq(ir.TInt64(), 0, 4), sp),
				Init: ir.EInt(0, ir.TInt64(), sp), ElemVar: "x", AccVar: "a", MaxSteps: 4,
				Step: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EBool(true, sp), Span: sp},
						Span: sp,
					}},
					Body: &ir.Expr{Kind: ir.ExprFoldContinue, Value: ir.EVar("a", ir.TInt64(), sp), Span: sp},
					Span: sp,
				},
				Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "repeat_init_type_mismatch",
			ret:  ir.TUInt64(),
			body: &ir.Expr{
				Kind: ir.ExprRepeat, MaxIters: 4,
				Inits: []ir.LetBinding{{Name: "i", Type: ir.TBool(), Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp}},
				Body:  &ir.Expr{Kind: ir.ExprBreak, Value: ir.EUInt(1, ir.TUInt64(), sp), Span: sp},
				Span:  sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "repeat_inconsistent_break_types",
			ret:  ir.TInt64(),
			body: &ir.Expr{
				Kind: ir.ExprRepeat, MaxIters: 4,
				Body: &ir.Expr{
					Kind: ir.ExprIf, Cond: ir.EBool(true, sp),
					Then: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
					Else: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EBool(false, sp), Span: sp},
					Span: sp,
				},
				Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "repeat_continue_wrong_arg_type",
			ret:  ir.TUInt64(),
			body: &ir.Expr{
				Kind: ir.ExprRepeat, MaxIters: 4,
				Inits: []ir.LetBinding{{Name: "i", Type: ir.TUInt64(), Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp}},
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{Kind: ir.ExprContinue, Args: []*ir.Expr{ir.EBool(true, sp)}, Span: sp},
						Span: sp,
					}},
					Body: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("i", ir.TUInt64(), sp), Span: sp},
					Span: sp,
				},
				Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "match_pattern_some_on_int",
			ret:  ir.TInt64(),
			body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EInt(1, ir.TInt64(), sp),
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}, Span: sp}, Body: ir.EInt(1, ir.TInt64(), sp), Span: sp},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Body: ir.EInt(2, ir.TInt64(), sp), Span: sp},
				},
				Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "match_pattern_const_type_mismatch",
			ret:  ir.TInt64(),
			body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EBool(true, sp),
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EInt(42, ir.TInt64(), sp), Span: sp}, Body: ir.EInt(1, ir.TInt64(), sp), Span: sp},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Body: ir.EInt(2, ir.TInt64(), sp), Span: sp},
				},
				Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "match_nested_some_const_not_exhaustive",
			ret:  ir.TInt64(),
			body: &ir.Expr{
				Kind: ir.ExprMatch, Target: &ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatConst, Const: ir.EInt(1, ir.TInt64(), sp), Span: sp}}, Span: sp}, Body: ir.EInt(1, ir.TInt64(), sp), Span: sp},
					{Pattern: &ir.Pattern{Kind: ir.PatNone, Span: sp}, Body: ir.EInt(0, ir.TInt64(), sp), Span: sp},
				},
				Span: sp,
			},
			wantCode: ir.ErrCover,
		},
		{
			name: "make_closure_annotated_bool",
			ret:  ir.TBool(),
			body: &ir.Expr{
				Kind: ir.ExprMakeClosure, ClosureTag: "bad",
				Body: ir.EInt(1, ir.TInt64(), sp), Type: ir.TBool(), Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name: "make_closure_body_return_mismatch",
			ret:  clI64,
			body: &ir.Expr{
				Kind: ir.ExprMakeClosure, ClosureTag: "c1",
				Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
				Body:   ir.EBool(true, sp),
				Type:   clI64, Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name:     "call_closure_wrong_arg_type",
			params:   []ir.ParamDecl{{Name: "cl", Type: clI64, Span: sp}},
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprCallClosure, Target: ir.EVar("cl", clI64, sp), Args: []*ir.Expr{ir.EBool(true, sp)}, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "call_closure_wrong_arity",
			params:   []ir.ParamDecl{{Name: "cl", Type: clI64, Span: sp}},
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprCallClosure, Target: ir.EVar("cl", clI64, sp), Args: nil, Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "checkpoint_wrong_return_bool",
			effects:  allEff,
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprCheckpoint, Value: ir.EInt(1, ir.TInt64(), sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "restore_wrong_input_bool",
			effects:  allEff,
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprRestore, Value: ir.EBool(true, sp), Type: ir.TInt64(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "reconcile_non_ticket_target",
			effects:  allEff,
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprReconcile, Target: ir.EBool(true, sp), Value: ir.EStr("op1", 16, sp), Type: ir.TInt64(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "reconcile_wrong_return_bool",
			effects:  allEff,
			params:   []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprReconcile, Target: ir.EVar("tk", tkT, sp), Value: ir.EStr("op1", 16, sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "spawn_annotated_bool",
			effects:  allEff,
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprSpawn, Actor: "w", Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "send_non_actor_target",
			effects:  allEff,
			ret:      ir.TUnit(),
			body:     &ir.Expr{Kind: ir.ExprSend, Target: ir.EBool(true, sp), Value: ir.EStr("hi", 16, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "send_wrong_message_type",
			effects:  allEff,
			params:   []ir.ParamDecl{{Name: "a", Type: actorRefT, Span: sp}},
			ret:      ir.TUnit(),
			body:     &ir.Expr{Kind: ir.ExprSend, Target: ir.EVar("a", actorRefT, sp), Value: ir.EBool(true, sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "ask_wrong_return_bool",
			effects:  allEff,
			params:   []ir.ParamDecl{{Name: "a", Type: actorRefT, Span: sp}},
			ret:      ir.TBool(),
			body:     &ir.Expr{Kind: ir.ExprAsk, Target: ir.EVar("a", actorRefT, sp), Value: ir.EStr("q", 32, sp), Type: ir.TBool(), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:    "select_non_waitable_source",
			effects: allEff,
			ret:     ir.TInt64(),
			body: &ir.Expr{
				Kind: ir.ExprSelect,
				SelectArms: []ir.SelectArm{{
					Name: "a", Source: ir.EBool(true, sp), Body: ir.EInt(1, ir.TInt64(), sp), Span: sp,
				}},
				Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name:    "quorum_wrong_return_uint64",
			effects: allEff,
			ret:     ir.TUInt64(),
			body: &ir.Expr{
				Kind: ir.ExprQuorum, Quorum: 1,
				Branches: []ir.ConcurrentBranch{
					{Name: "a", Expr: ir.EBool(true, sp)},
					{Name: "b", Expr: ir.EBool(false, sp)},
				},
				Type: ir.TUInt64(), Span: sp,
			},
			wantCode: ir.ErrType,
		},
		{
			name:     "deadline_non_duration_value",
			effects:  allEff,
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprDeadline, Value: ir.EBool(true, sp), Body: ir.EInt(1, ir.TInt64(), sp), Span: sp},
			wantCode: ir.ErrType,
		},
		{
			name:     "compensate_undeclared_compensator",
			effects:  allEff,
			ret:      ir.TInt64(),
			body:     &ir.Expr{Kind: ir.ExprCompensate, Compensator: "no_such_comp", Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
			wantCode: ir.ErrScope,
		},
		{
			name:     "cancel_non_ticket_target",
			effects:  allEff,
			ret:      ir.TUnit(),
			body:     &ir.Expr{Kind: ir.ExprCancel, Target: ir.EBool(true, sp), Span: sp},
			wantCode: ir.ErrType,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("bad_core_" + tc.name)
			p.Profile.AllowFloat64 = tc.allowF64
			p.Effects = []ir.EffectDecl{{
				Name: "eff", Kind: ir.EffAwait, RequestType: ir.TBool(), ResultType: ir.TInt64(),
				RequiredCapability: "cap", MaxCalls: 2, MaxRequestBytes: 64, MaxResultBytes: 64,
				DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
			}}
			p.Actors = []ir.ActorDecl{{
				Name: "w", StateType: ir.TInt64(), MessageType: ir.TUtf8(1, 32), ReplyType: ir.TInt64(),
				MailboxLimit: 8, Backpressure: ir.BackpressureReject, Budget: ir.BudgetSpec{MaxSteps: 64, Span: sp}, Span: sp,
			}}
			p.Functions = []ir.FuncDecl{{
				Name:    "f",
				Params:  tc.params,
				Return:  tc.ret,
				Effects: tc.effects,
				Body:    tc.body,
				Span:    sp,
			}}
			res, diags := ir.Verify(p)
			if res.Valid || !diags.HasCode(tc.wantCode) {
				t.Fatalf("expected %s for %s, got valid=%v diags=%v", tc.wantCode, tc.name, res.Valid, diags)
			}
		})
	}
}

func TestSoundnessNegativeSpecs(t *testing.T) {
	sp := spanAt("bad_specs.fari", 50, 1)

	t.Run("state_machine_init_return_mismatch", func(t *testing.T) {
		p := ir.NewProgram("bad_sm_init")
		p.Functions = []ir.FuncDecl{
			{Name: "init", Return: ir.TBool(), Body: ir.EBool(true, sp), Span: sp},
			{Name: "step", Return: ir.TInt64(), Body: ir.EInt(0, ir.TInt64(), sp), Span: sp},
		}
		p.StateMachine = &ir.StateMachineSpec{
			InitFn: "init", StepFn: "step", StateType: ir.TInt64(),
			Budget:     ir.BudgetSpec{MaxSteps: 10, Span: sp},
			Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, Span: sp},
			Span:       sp,
		}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for state_machine InitFn mismatch, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("actor_init_expr_type_mismatch", func(t *testing.T) {
		p := ir.NewProgram("bad_actor_init")
		p.Actors = []ir.ActorDecl{{
			Name: "a", StateType: ir.TInt64(), InitExpr: ir.EBool(true, sp),
			MailboxLimit: 4, Backpressure: ir.BackpressureReject, Span: sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for actor InitExpr mismatch, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("property_non_bool_invariant", func(t *testing.T) {
		p := ir.NewProgram("bad_prop")
		p.Properties = []ir.PropertySpec{{
			Name: "p1", Invariant: ir.EInt(1, ir.TInt64(), sp), MaxCases: 10, Span: sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for non-Bool property invariant, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("ui_vnode_non_bool_cond", func(t *testing.T) {
		p := ir.NewProgram("bad_vnode")
		p.UIs = []ir.UISpec{{
			Name: "u", RootComponent: "c",
			Components: []ir.UIComponentSpec{{
				Name: "c", StateType: ir.TUnit(),
				View: &ir.VNodeSpec{Kind: ir.VNodeIf, Cond: ir.EInt(1, ir.TInt64(), sp), Span: sp},
				Span: sp,
			}},
			Span: sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for non-Bool UI VNode Cond, got valid=%v diags=%v", res.Valid, diags)
		}
	})
}

func TestVerifyHardeningRegressions(t *testing.T) {
	sp := spanAt("harden_ir.fari", 12, 3)

	t.Run("mutual_recursion_unbounded_callee_rejected_and_bounded_accepted", func(t *testing.T) {
		p := ir.NewProgram("mutual_scc")
		p.Functions = []ir.FuncDecl{
			{
				Name: "a", MaxWork: 5,
				Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
				Return: ir.TInt64(),
				Body:   &ir.Expr{Kind: ir.ExprCall, Name: "b", Args: []*ir.Expr{ir.EVar("n", ir.TInt64(), sp)}, Type: ir.TInt64(), Span: sp},
				Span:   sp,
			},
			{
				Name:   "b",
				Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
				Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBinary(ir.OpLe, ir.EVar("n", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
					Then: ir.EInt(0, ir.TInt64(), sp),
					Else: &ir.Expr{Kind: ir.ExprCall, Name: "a", Args: []*ir.Expr{ir.EVar("n", ir.TInt64(), sp)}, Type: ir.TInt64(), Span: sp},
					Type: ir.TInt64(), Span: sp,
				},
				Span: sp,
			},
		}
		res, diags := ir.Verify(p)
		if res.Valid || !diags.HasCode(ir.ErrRecur) {
			t.Fatalf("expected F5-RECUR for unbounded mutual recursion b in SCC, got valid=%v diags=%v", res.Valid, diags)
		}
		p.Functions[1].MaxWork = 5
		if res, diags := ir.Verify(p); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected bounded mutual recursion to pass, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("type_never_bottom_asymmetry_and_expr_return", func(t *testing.T) {
		p := ir.NewProgram("never_flow")
		p.Functions = []ir.FuncDecl{{
			Name: "bad_ret_never", Return: ir.TNever(),
			Body: ir.EInt(42, ir.TInt64(), sp), Span: sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE returning Int64 from Never function, got valid=%v diags=%v", res.Valid, diags)
		}

		p2 := ir.NewProgram("never_cast")
		p2.Functions = []ir.FuncDecl{{
			Name: "bad_cast", Return: ir.TNever(),
			Body: &ir.Expr{Kind: ir.ExprCast, Value: ir.EInt(1, ir.TInt64(), sp), Type: ir.TNever(), Span: sp}, Span: sp,
		}}
		if res, diags := ir.Verify(p2); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE casting Int64 to Never, got valid=%v diags=%v", res.Valid, diags)
		}

		p3 := ir.NewProgram("good_expr_return_in_if")
		p3.Functions = []ir.FuncDecl{{
			Name: "ok_branch", Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: ir.EBool(true, sp),
				Then: &ir.Expr{Kind: ir.ExprReturn, Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
				Else: ir.EInt(2, ir.TInt64(), sp),
				Type: ir.TInt64(), Span: sp,
			},
			Span: sp,
		}}
		if res, diags := ir.Verify(p3); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid ExprReturn in branch, got valid=%v diags=%v", res.Valid, diags)
		}

		p4 := ir.NewProgram("seq_never_then_mixed")
		seqExpr := &ir.Expr{
			Kind:     ir.ExprSeqLit,
			Capacity: 4,
			Args: []*ir.Expr{
				{Kind: ir.ExprReturn, Value: ir.EInt(0, ir.TInt64(), sp), Span: sp},
				ir.EInt(2, ir.TInt64(), sp),
				ir.EStr("bad", 8, sp),
			},
			Span: sp,
		}
		p4.Functions = []ir.FuncDecl{{
			Name: "bad_seq", Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "s", Mutable: false,
					Value: seqExpr, Span: sp,
				}},
				Body: ir.EInt(0, ir.TInt64(), sp),
				Type: ir.TInt64(), Span: sp,
			},
			Span: sp,
		}}
		if res, diags := ir.Verify(p4); res.Valid || !diags.HasCode(ir.ErrType) {
			t.Fatalf("expected F5-TYPE for mixed SeqLit starting with Never/return, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("closure_type_and_compensator_and_spec_unknown_effects", func(t *testing.T) {
		p := ir.NewProgram("closure_eff")
		p.Functions = []ir.FuncDecl{{
			Name: "f",
			Params: []ir.ParamDecl{{
				Name: "cb",
				Type: ir.TClosure("c", []*ir.Type{ir.TInt64()}, ir.TInt64(), ir.NewEffectRow("unknown_eff"), 0, false),
				Span: sp,
			}},
			Return: ir.TUnit(), Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp}, Span: sp,
		}}
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrEffect) {
			t.Fatalf("expected F5-EFFECT for unknown effect on closure type, got valid=%v diags=%v", res.Valid, diags)
		}

		p2 := ir.NewProgram("comp_eff")
		p2.Effects = []ir.EffectDecl{{
			Name: "ext", Kind: ir.EffExternal, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "cap", MaxCalls: 2, MaxRequestBytes: 32, MaxResultBytes: 32,
			DeadlineMS: 100, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		}}
		p2.Functions = []ir.FuncDecl{
			{Name: "undo", Effects: ir.NewEffectRow("ext"), Return: ir.TUnit(), Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp}, Span: sp},
			{
				Name: "caller", Return: ir.TInt64(),
				Body: &ir.Expr{Kind: ir.ExprCompensate, Compensator: "undo", Value: ir.EInt(1, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
				Span: sp,
			},
		}
		if res, diags := ir.Verify(p2); res.Valid || !diags.HasCode(ir.ErrEffect) {
			t.Fatalf("expected F5-EFFECT for compensator calling undeclared effect, got valid=%v diags=%v", res.Valid, diags)
		}

		p3 := ir.NewProgram("spec_unknown_eff")
		p3.Actors = []ir.ActorDecl{{
			Name: "a", StateType: ir.TInt64(), MailboxLimit: 4, Backpressure: ir.BackpressureReject,
			Effects: ir.NewEffectRow("missing_actor_eff"), Span: sp,
		}}
		p3.Services = []ir.ServiceSpec{{
			Name: "svc",
			Routes: []ir.RouteSpec{{
				Name: "r", Method: "GET", Path: "/x", Effects: ir.NewEffectRow("missing_route_eff"), Span: sp,
			}},
			Span: sp,
		}}
		p3.UIs = []ir.UISpec{{
			Name: "u", Interactive: true, RootComponent: "home",
			Components: []ir.UIComponentSpec{{
				Name: "home", StateType: ir.TInt64(),
				Handlers: []ir.UIEventHandler{{
					EventName: "ev", Effects: ir.NewEffectRow("missing_ui_eff"),
					Body: ir.EInt(1, ir.TInt64(), sp), Span: sp,
				}},
				Span: sp,
			}},
			Span: sp,
		}}
		res, diags := ir.Verify(p3)
		if res.Valid || !diags.HasCode(ir.ErrEffect) {
			t.Fatalf("expected F5-EFFECT on actor/route/ui specs, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("linear_shadowing_and_pattern_dropping_rejected", func(t *testing.T) {
		tkT := ir.TTicket("ping", ir.TInt64())
		effDecl := ir.EffectDecl{
			Name: "ping", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "p", MaxCalls: 4, MaxRequestBytes: 32, MaxResultBytes: 32,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		}
		consumeFn := func(e *ir.Expr) *ir.Expr {
			return &ir.Expr{Kind: ir.ExprReconcile, Target: e, Value: ir.EStr("op", 16, sp), Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 16)), Span: sp}
		}

		// Branch consumes outer linear tk then shadows tk; other branch does not consume outer tk.
		p1 := ir.NewProgram("branch_shadow")
		p1.Effects = []ir.EffectDecl{effDecl}
		p1.Functions = []ir.FuncDecl{{
			Name: "f", Params: []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Effects: ir.NewEffectRow("ping", string(ir.EffAwait)),
			Return:  ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprIf, Cond: ir.EBool(true, sp),
				Then: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtExpr, Expr: consumeFn(ir.EVar("tk", tkT, sp)), Span: sp},
						{Kind: ir.StmtLet, Name: "tk", Value: ir.EInt(9, ir.TInt64(), sp), Span: sp},
					},
					Body: ir.EVar("tk", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
				},
				Else: ir.EInt(1, ir.TInt64(), sp),
				Type: ir.TInt64(), Span: sp,
			},
			Span: sp,
		}}
		if res, diags := ir.Verify(p1); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for linear shadow inconsistency in branch, got valid=%v diags=%v", res.Valid, diags)
		}

		// Wildcard discarding linear ticket.
		p2 := ir.NewProgram("wildcard_linear")
		p2.Effects = []ir.EffectDecl{effDecl}
		p2.Functions = []ir.FuncDecl{{
			Name: "f", Params: []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("tk", tkT, sp), Type: ir.TInt64(),
				Arms: []ir.MatchArm{{
					Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp},
					Body:    ir.EInt(1, ir.TInt64(), sp), Span: sp,
				}},
				Span: sp,
			},
			Span: sp,
		}}
		if res, diags := ir.Verify(p2); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE discarding linear Ticket via wildcard pattern, got valid=%v diags=%v", res.Valid, diags)
		}

		// Record pattern omitting linear field.
		p3 := ir.NewProgram("record_omit_linear")
		p3.Effects = []ir.EffectDecl{effDecl}
		recT := ir.TRecord("", ir.FieldDecl{Name: "tk", Type: tkT, Span: sp}, ir.FieldDecl{Name: "n", Type: ir.TInt64(), Span: sp})
		p3.Types = []ir.TypeDecl{{Name: "Holder", Body: recT, Span: sp}}
		p3.Functions = []ir.FuncDecl{{
			Name: "f", Params: []ir.ParamDecl{{Name: "h", Type: ir.TNamed("Holder"), Span: sp}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("h", ir.TNamed("Holder"), sp), Type: ir.TInt64(),
				Arms: []ir.MatchArm{{
					Pattern: &ir.Pattern{Kind: ir.PatRecord, Fields: []ir.FieldPattern{{Name: "n", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "n", Span: sp}, Span: sp}}, Span: sp},
					Body:    ir.EVar("n", ir.TInt64(), sp), Span: sp,
				}},
				Span: sp,
			},
			Span: sp,
		}}
		if res, diags := ir.Verify(p3); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for record pattern omitting linear field, got valid=%v diags=%v", res.Valid, diags)
		}

		// Choice pattern omitting linear variant field (bare variant pattern).
		p4 := ir.NewProgram("choice_omit_linear")
		p4.Effects = []ir.EffectDecl{effDecl}
		chT := ir.TChoice("", ir.VariantDecl{Name: "Hold", Tag: 1, Fields: []ir.FieldDecl{{Name: "tk", Type: tkT, Span: sp}}, Span: sp})
		p4.Types = []ir.TypeDecl{{Name: "HolderC", Body: chT, Span: sp}}
		p4.Functions = []ir.FuncDecl{{
			Name: "f", Params: []ir.ParamDecl{{Name: "c", Type: ir.TNamed("HolderC"), Span: sp}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("c", ir.TNamed("HolderC"), sp), Type: ir.TInt64(),
				Arms: []ir.MatchArm{{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Hold", Span: sp},
					Body:    ir.EInt(1, ir.TInt64(), sp), Span: sp,
				}},
				Span: sp,
			},
			Span: sp,
		}}
		if res, diags := ir.Verify(p4); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for choice pattern dropping linear variant field, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("record_update_nominal_mismatch_data_ops_and_ui_specs", func(t *testing.T) {
		p := ir.NewProgram("nominal_and_ops")
		p.Types = []ir.TypeDecl{
			{Name: "A", Body: ir.TRecord("", ir.FieldDecl{Name: "x", Type: ir.TInt64(), Span: sp}), Span: sp},
			{Name: "B", Body: ir.TRecord("", ir.FieldDecl{Name: "x", Type: ir.TInt64(), Span: sp}), Span: sp},
		}
		p.Functions = []ir.FuncDecl{
			{
				Name: "bad_upd", Params: []ir.ParamDecl{{Name: "a", Type: ir.TNamed("A"), Span: sp}}, Return: ir.TNamed("A"),
				Body: &ir.Expr{
					Kind: ir.ExprRecordUpdate, TypeName: "B", Target: ir.EVar("a", ir.TNamed("A"), sp),
					Fields: []ir.FieldInit{{Name: "x", Value: ir.EInt(2, ir.TInt64(), sp), Span: sp}}, Type: ir.TNamed("A"), Span: sp,
				},
				Span: sp,
			},
			{
				Name: "bad_div_dur", Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprTimeOp, TimeOp: ir.DurationDiv,
					Args: []*ir.Expr{
						{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 10, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp},
						{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 0, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp},
					},
					Type: ir.TInt64(), Span: sp,
				},
				Span: sp,
			},
			{
				Name: "bad_to_unit", Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprTimeOp, TimeOp: ir.DurationToUnit,
					Args: []*ir.Expr{{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 10, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp}},
					Type: ir.TInt64(), Span: sp,
				},
				Span: sp,
			},
			{
				Name: "bad_restore_never", Effects: ir.NewEffectRow(string(ir.EffCheckpoint)), Return: ir.TNever(),
				Body: &ir.Expr{Kind: ir.ExprRestore, Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBytes, Type: ir.TBytes(0, 8), Span: sp}, Type: ir.TNever(), Span: sp},
				Span: sp,
			},
		}
		p.UIs = []ir.UISpec{{
			Name: "ui", RootComponent: "A",
			Components: []ir.UIComponentSpec{
				{Name: "A", StateType: ir.TUnit(), View: &ir.VNodeSpec{Kind: ir.VNodeComponent, Component: "B", Span: sp}, Span: sp},
				{Name: "B", StateType: ir.TUnit(), View: &ir.VNodeSpec{Kind: ir.VNodeComponent, Component: "A", Span: sp}, Span: sp},
			},
			Routes: []ir.UIRouteSpec{{Path: "/missing", Component: "Nope", Span: sp}},
			Span:   sp,
		}}
		res, diags := ir.Verify(p)
		if res.Valid || !diags.HasCode(ir.ErrType) || !diags.HasCode(ir.ErrBound) || !diags.HasCode(ir.ErrUnit) || !diags.HasCode(ir.ErrRecur) || !diags.HasCode(ir.ErrScope) {
			t.Fatalf("expected F5-TYPE, F5-BOUND, F5-UNIT, F5-RECUR, F5-SCOPE across checks, got %v", diags)
		}
	})

	t.Run("cyclic_type_and_deep_expr_fail_without_overflow", func(t *testing.T) {
		cyc := ir.TOption(nil)
		cyc.Elem = cyc
		_ = cyc.String()
		_ = cyc.Discipline()
		_ = ir.EqualType(cyc, cyc)

		deep := ir.EInt(1, ir.TInt64(), sp)
		for i := 0; i < 600; i++ {
			deep = &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNeg, Value: deep, Type: ir.TInt64(), Span: sp}
		}
		cycExpr := &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNeg, Type: ir.TInt64(), Span: sp}
		cycExpr.Value = cycExpr
		ir.WalkExpr(cycExpr, func(*ir.Expr) bool { return true })

		p := ir.NewProgram("cyclic_deep")
		p.Types = []ir.TypeDecl{{Name: "Cyc", Body: cyc, Span: sp}}
		p.Functions = []ir.FuncDecl{
			{Name: "deep_fn", Return: ir.TInt64(), Body: deep, Span: sp},
			{Name: "cyc_fn", Return: ir.TInt64(), Body: cycExpr, Span: sp},
		}
		res, diags := ir.Verify(p)
		if res.Valid || !diags.HasCode(ir.ErrLimit) || !diags.HasCode(ir.ErrRecur) {
			t.Fatalf("expected F5-LIMIT and F5-RECUR for deep/cyclic IR, got %v", diags)
		}
	})
}

func TestVerifyLinearConsumeThenShadowPropagation(t *testing.T) {
	sp := spanAt("linear_shadow_prop.fari", 10, 1)
	tkT := ir.TTicket("e", ir.TInt64())
	unitExpr := func() *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp}
	}
	cancelVar := func(name string) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprCancel, Target: ir.EVar(name, tkT, sp), Type: ir.TUnit(), Span: sp}
	}
	dur10ms := func() *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 10, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp}
	}
	consumeAndShadowBlock := func(name string) *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtExpr, Expr: cancelVar(name), Span: sp},
				{Kind: ir.StmtLet, Name: name, Type: ir.TInt64(), Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
			},
			Body: unitExpr(),
			Type: ir.TUnit(),
			Span: sp,
		}
	}
	makeProg := func(name string, params []ir.ParamDecl, effects ir.EffectRow, body *ir.Expr) *ir.Program {
		p := ir.NewProgram(name)
		p.Effects = []ir.EffectDecl{{
			Name: "e", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "cap", MaxCalls: 4, MaxRequestBytes: 32, MaxResultBytes: 32,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		}}
		p.Functions = []ir.FuncDecl{{
			Name: "f", Params: params, Effects: effects, Return: ir.TUnit(), Body: body, Span: sp,
		}}
		return p
	}

	t.Run("block_consume_then_shadow_double_use_rejected", func(t *testing.T) {
		body := &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtLet, Name: "_", Value: consumeAndShadowBlock("tk"), Span: sp},
			},
			Body: cancelVar("tk"),
			Type: ir.TUnit(), Span: sp,
		}
		p := makeProg("blk_double_use", []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}}, ir.NewEffectRow(string(ir.EffAwait)), body)
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-use after block consume+shadow, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("nested_block_consume_then_shadow_double_use_rejected", func(t *testing.T) {
		outerDo := &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtLet, Name: "_", Value: consumeAndShadowBlock("tk"), Span: sp},
				{Kind: ir.StmtLet, Name: "tk", Type: ir.TInt64(), Value: ir.EInt(2, ir.TInt64(), sp), Span: sp},
			},
			Body: unitExpr(),
			Type: ir.TUnit(), Span: sp,
		}
		body := &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "_", Value: outerDo, Span: sp}},
			Body:  cancelVar("tk"),
			Type:  ir.TUnit(), Span: sp,
		}
		p := makeProg("nested_blk_double_use", []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}}, ir.NewEffectRow(string(ir.EffAwait)), body)
		if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-use after nested block consume+shadow, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("if_branch_block_consume_then_shadow_positive_and_mismatch_negative", func(t *testing.T) {
		params := []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}}
		goodBody := &ir.Expr{
			Kind: ir.ExprIf,
			Cond: ir.EVar("flag", ir.TBool(), sp),
			Then: consumeAndShadowBlock("tk"),
			Else: cancelVar("tk"),
			Type: ir.TUnit(), Span: sp,
		}
		pGood := makeProg("if_shadow_ok", params, ir.NewEffectRow(string(ir.EffAwait)), goodBody)
		if res, diags := ir.Verify(pGood); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid program when both if branches consume tk (one via consume+shadow block), got valid=%v diags=%v", res.Valid, diags)
		}

		badBody := &ir.Expr{
			Kind: ir.ExprIf,
			Cond: ir.EVar("flag", ir.TBool(), sp),
			Then: consumeAndShadowBlock("tk"),
			Else: unitExpr(),
			Type: ir.TUnit(), Span: sp,
		}
		pBad := makeProg("if_shadow_mismatch", params, ir.NewEffectRow(string(ir.EffAwait)), badBody)
		if res, diags := ir.Verify(pBad); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for inconsistent if branch after consume+shadow, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("deadline_without_else_consume_then_shadow_double_use_rejected_and_single_use_accepted", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock))
		params := []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}}
		dl := &ir.Expr{
			Kind: ir.ExprDeadline, Value: dur10ms(), Body: consumeAndShadowBlock("tk"),
			Type: ir.TUnit(), Span: sp,
		}
		pGood := makeProg("deadline_shadow_ok", params, effs, dl)
		if res, diags := ir.Verify(pGood); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid deadline without else after consume+shadow, got valid=%v diags=%v", res.Valid, diags)
		}

		dlDouble := &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "_", Value: dl, Span: sp}},
			Body:  cancelVar("tk"),
			Type:  ir.TUnit(), Span: sp,
		}
		pBad := makeProg("deadline_shadow_double_use", params, effs, dlDouble)
		if res, diags := ir.Verify(pBad); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-use after deadline without else consume+shadow, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("expr_let_consume_then_shadow_and_unconsumed_shadow", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait))
		params := []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}}

		// Statement-form ExprLet (Body == nil) inside ExprBlock shadows consumed outer tk, followed by double-use.
		blkStmtExprLet := &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprLet, Name: "tk", Value: ir.EInt(1, ir.TInt64(), sp), Span: sp}, Span: sp},
			},
			Body: unitExpr(),
			Type: ir.TUnit(), Span: sp,
		}
		pBadStmtLet := makeProg("expr_let_nil_body_double_use", params, effs, &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "_", Value: blkStmtExprLet, Span: sp}},
			Body:  cancelVar("tk"),
			Type:  ir.TUnit(), Span: sp,
		})
		if res, diags := ir.Verify(pBadStmtLet); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-use after ExprLet(Body=nil) consume+shadow, got valid=%v diags=%v", res.Valid, diags)
		}

		// Scoped ExprLet (Body != nil) binds linear x, Body consumes x then shadows x via ExprLet(Body=nil): valid!
		pGoodScopedLet := makeProg("expr_let_scoped_consume_shadow", params, effs, &ir.Expr{
			Kind: ir.ExprLet, Name: "x", Value: ir.EVar("tk", tkT, sp),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtExpr, Expr: cancelVar("x"), Span: sp},
					{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprLet, Name: "x", Value: ir.EInt(1, ir.TInt64(), sp), Span: sp}, Span: sp},
				},
				Body: unitExpr(),
				Type: ir.TUnit(), Span: sp,
			},
			Type: ir.TUnit(), Span: sp,
		})
		if res, diags := ir.Verify(pGoodScopedLet); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid ExprLet(Body!=nil) consume+shadow, got valid=%v diags=%v", res.Valid, diags)
		}

		// Scoped ExprLet (Body != nil) binds linear x, Body shadows x with Int64 WITHOUT consuming x: must fail!
		pBadScopedLet := makeProg("expr_let_scoped_unconsumed_shadow", params, effs, &ir.Expr{
			Kind: ir.ExprLet, Name: "x", Value: ir.EVar("tk", tkT, sp),
			Body: &ir.Expr{Kind: ir.ExprLet, Name: "x", Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
			Type: ir.TUnit(), Span: sp,
		})
		if res, diags := ir.Verify(pBadScopedLet); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for ExprLet(Body!=nil) shadowing unconsumed linear binding, got valid=%v diags=%v", res.Valid, diags)
		}
	})
}

func TestVerifyLinearControlFlowGuardRetryShortCircuit(t *testing.T) {
	sp := ir.Span{File: "linear_ctrl.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 10}}
	tkT := ir.TTicket("e", ir.TInt64())
	afT := ir.TVar("Aff", ir.UseAffine)
	resT := ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))
	effDecl := ir.EffectDecl{
		Name: "e", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
		RequiredCapability: "e", MaxCalls: 4, MaxRequestBytes: 32, MaxResultBytes: 32, DeadlineMS: 500,
		Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
	}
	resEffDecl := ir.EffectDecl{
		Name: "e_res", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: resT,
		RequiredCapability: "e_res", MaxCalls: 4, MaxRequestBytes: 32, MaxResultBytes: 32, DeadlineMS: 500,
		Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
	}
	consumeResFn := ir.FuncDecl{
		Name:    "consume_res",
		Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
		Return:  resT,
		Effects: ir.NewEffectRow(string(ir.EffAwait)),
		Body: &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprCancel, Target: ir.EVar("tk", tkT, sp), Type: ir.TUnit(), Span: sp}, Span: sp}},
			Body:  &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EInt(7, ir.TInt64(), sp), Type: resT, Span: sp},
			Type:  resT, Span: sp,
		},
		Span: sp,
	}

	unitExpr := func() *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp}
	}
	cancelVar := func(name string) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprCancel, Target: ir.EVar(name, tkT, sp), Type: ir.TUnit(), Span: sp}
	}
	reqTicket := func() *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprPerform, Effect: "e",
			Value: ir.EInt(1, ir.TInt64(), sp), Type: tkT, Span: sp,
		}
	}
	dur10ms := func() *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 10, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp}
	}
	spendFn := ir.FuncDecl{
		Name:    "spend",
		Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
		Return:  ir.TBool(),
		Effects: ir.NewEffectRow(string(ir.EffAwait)),
		Body: &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
			Body:  ir.EBool(true, sp),
			Type:  ir.TBool(), Span: sp,
		},
		Span: sp,
	}
	spendAffineFn := ir.FuncDecl{
		Name:   "spend_af",
		Params: []ir.ParamDecl{{Name: "af", Type: afT, Span: sp}},
		Return: ir.TBool(),
		Body: &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprDrop, Name: "af", Type: ir.TUnit(), Span: sp}, Span: sp}},
			Body:  ir.EBool(true, sp),
			Type:  ir.TBool(), Span: sp,
		},
		Span: sp,
	}
	callSpend := func(name string) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprCall, Name: "spend", Args: []*ir.Expr{ir.EVar(name, tkT, sp)}, Type: ir.TBool(), Span: sp}
	}
	callSpendAf := func(name string) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprCall, Name: "spend_af", Args: []*ir.Expr{ir.EVar(name, afT, sp)}, Type: ir.TBool(), Span: sp}
	}
	makeProg := func(fn ir.FuncDecl) *ir.Program {
		p := ir.NewProgram("linear_ctrl_test")
		p.Effects = []ir.EffectDecl{effDecl, resEffDecl}
		p.Functions = []ir.FuncDecl{spendFn, spendAffineFn, consumeResFn, fn}
		return p
	}

	t.Run("early_return_leaks_and_guard_clause_accepted", func(t *testing.T) {
		params := []ir.ParamDecl{{Name: "stop", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}}
		effs := ir.NewEffectRow(string(ir.EffAwait))

		// Rejected: StmtIf with StmtReturn leaks tk.
		pLeakStmt := makeProg(ir.FuncDecl{
			Name: "leak_stmt_ret", Params: params, Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtIf,
					Cond: ir.EVar("stop", ir.TBool(), sp),
					Then: []*ir.Stmt{{Kind: ir.StmtReturn, Value: unitExpr(), Span: sp}},
					Span: sp,
				}},
				Body: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pLeakStmt); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for StmtReturn leaking linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: ExprIf with ExprReturn leaks tk.
		pLeakExpr := makeProg(ir.FuncDecl{
			Name: "leak_expr_ret", Params: params, Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtExpr,
					Expr: &ir.Expr{
						Kind: ir.ExprIf,
						Cond: ir.EVar("stop", ir.TBool(), sp),
						Then: &ir.Expr{Kind: ir.ExprReturn, Value: unitExpr(), Span: sp},
						Type: ir.TUnit(), Span: sp,
					},
					Span: sp,
				}},
				Body: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pLeakExpr); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for ExprReturn leaking linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: StmtIf guard clause consumes tk then returns, followed by cancel(tk).
		pGuardStmt := makeProg(ir.FuncDecl{
			Name: "guard_stmt_ok", Params: params, Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtIf,
					Cond: ir.EVar("stop", ir.TBool(), sp),
					Then: []*ir.Stmt{
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
						{Kind: ir.StmtReturn, Value: unitExpr(), Span: sp},
					},
					Span: sp,
				}},
				Body: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pGuardStmt); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid guard clause with StmtReturn, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: both if branches consume tk and return (no bogus post-body unconsumed error).
		pBothRet := makeProg(ir.FuncDecl{
			Name: "both_ret_ok", Params: params, Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: ir.EVar("stop", ir.TBool(), sp),
				Then: &ir.Expr{
					Kind:  ir.ExprBlock,
					Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
					Body:  &ir.Expr{Kind: ir.ExprReturn, Value: unitExpr(), Span: sp},
					Type:  ir.TNever(), Span: sp,
				},
				Else: &ir.Expr{
					Kind:  ir.ExprBlock,
					Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
					Body:  &ir.Expr{Kind: ir.ExprReturn, Value: unitExpr(), Span: sp},
					Type:  ir.TNever(), Span: sp,
				},
				Type: ir.TNever(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pBothRet); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid when both branches consume tk and return, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("diverging_branches_in_match_select_deadline", func(t *testing.T) {
		chT := ir.TChannel(ir.TInt64(), 4)
		effs := ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock))

		// Match: arm 0 cancels tk and returns; arm 1 continues; cancel(tk) after match -> valid!
		pMatchOK := makeProg(ir.FuncDecl{
			Name:    "match_diverge_ok",
			Params:  []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtExpr,
					Expr: &ir.Expr{
						Kind: ir.ExprMatch, Value: ir.EVar("flag", ir.TBool(), sp),
						Arms: []ir.MatchArm{
							{
								Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(true, sp), Span: sp},
								Body: &ir.Expr{
									Kind:  ir.ExprBlock,
									Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
									Body:  &ir.Expr{Kind: ir.ExprReturn, Value: unitExpr(), Span: sp},
									Type:  ir.TNever(), Span: sp,
								},
								Span: sp,
							},
							{
								Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(false, sp), Span: sp},
								Body:    unitExpr(),
								Span:    sp,
							},
						},
						Type: ir.TUnit(), Span: sp,
					},
					Span: sp,
				}},
				Body: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pMatchOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid match with diverging arm + post-match cancel, got valid=%v diags=%v", res.Valid, diags)
		}

		// Select: arm 0 cancels tk and returns; else continues; cancel(tk) after select -> valid!
		pSelectOK := makeProg(ir.FuncDecl{
			Name:    "select_diverge_ok",
			Params:  []ir.ParamDecl{{Name: "ch", Type: chT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtExpr,
					Expr: &ir.Expr{
						Kind: ir.ExprSelect,
						SelectArms: []ir.SelectArm{{
							Name: "a", Source: ir.EVar("ch", chT, sp), BindVar: "v",
							Body: &ir.Expr{
								Kind:  ir.ExprBlock,
								Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
								Body:  &ir.Expr{Kind: ir.ExprReturn, Value: unitExpr(), Span: sp},
								Type:  ir.TNever(), Span: sp,
							},
							Span: sp,
						}},
						Else: unitExpr(),
						Type: ir.TUnit(), Span: sp,
					},
					Span: sp,
				}},
				Body: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pSelectOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid select with diverging arm + post-select cancel, got valid=%v diags=%v", res.Valid, diags)
		}

		// Deadline with else: body cancels tk and returns; else continues; cancel(tk) after deadline -> valid!
		pDeadlineOK := makeProg(ir.FuncDecl{
			Name:    "deadline_diverge_ok",
			Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtExpr,
					Expr: &ir.Expr{
						Kind:  ir.ExprDeadline,
						Value: dur10ms(),
						Body: &ir.Expr{
							Kind:  ir.ExprBlock,
							Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
							Body:  &ir.Expr{Kind: ir.ExprReturn, Value: unitExpr(), Span: sp},
							Type:  ir.TNever(), Span: sp,
						},
						Else: unitExpr(),
						Type: ir.TUnit(), Span: sp,
					},
					Span: sp,
				}},
				Body: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pDeadlineOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid deadline with diverging body + post-deadline cancel, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("propagate_question_mark_linear_leak_and_valid", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait))
		// Rejected: r? runs while tk is still unconsumed.
		pLeak := makeProg(ir.FuncDecl{
			Name:    "prop_leak",
			Params:  []ir.ParamDecl{{Name: "r", Type: resT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  resT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "v", Value: &ir.Expr{Kind: ir.ExprPropagate, Value: ir.EVar("r", resT, sp), Span: sp}, Span: sp},
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("v", ir.TInt64(), sp), Type: resT, Span: sp},
				Type: resT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for `?` propagation leaking unconsumed linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: cancel(tk) before r?.
		pOKBefore := makeProg(ir.FuncDecl{
			Name:    "prop_ok_before",
			Params:  []ir.ParamDecl{{Name: "r", Type: resT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  resT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					{Kind: ir.StmtLet, Name: "v", Value: &ir.Expr{Kind: ir.ExprPropagate, Value: ir.EVar("r", resT, sp), Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("v", ir.TInt64(), sp), Type: resT, Span: sp},
				Type: resT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pOKBefore); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid `?` after consuming tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: consume_res(tk)? consumes tk as operand of `?`.
		pOKAwait := makeProg(ir.FuncDecl{
			Name:    "prop_ok_consume_operand",
			Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return:  resT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "v",
					Value: &ir.Expr{
						Kind:  ir.ExprPropagate,
						Value: &ir.Expr{Kind: ir.ExprCall, Name: "consume_res", Args: []*ir.Expr{ir.EVar("tk", tkT, sp)}, Type: resT, Span: sp},
						Span:  sp,
					},
					Span: sp,
				}},
				Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("v", ir.TInt64(), sp), Type: resT, Span: sp},
				Type: resT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pOKAwait); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid await(tk)? consuming tk in operand, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("break_continue_fold_exit_linear_checks", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), "e")

		// Rejected: repeat loop local linear tk leaked on ExprBreak.
		pBreakLeak := makeProg(ir.FuncDecl{
			Name: "break_leak", Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprRepeat, MaxIters: 3, Type: ir.TUnit(), Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
						{
							Kind: ir.StmtIf,
							Cond: ir.EVar("flag", ir.TBool(), sp),
							Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Value: unitExpr(), Span: sp}, Span: sp}},
							Span: sp,
						},
					},
					Body: cancelVar("tk"),
					Type: ir.TUnit(), Span: sp,
				},
			},
		})
		if res, diags := ir.Verify(pBreakLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for ExprBreak leaking local linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: repeat loop local linear tk leaked on StmtContinue.
		pContLeak := makeProg(ir.FuncDecl{
			Name: "cont_leak", Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtRepeat, MaxIters: 3, Span: sp,
					Body: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
						{Kind: ir.StmtIf, Cond: ir.EVar("flag", ir.TBool(), sp), Then: []*ir.Stmt{{Kind: ir.StmtContinue, Span: sp}}, Span: sp},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					},
				}},
				Body: unitExpr(),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pContLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for StmtContinue leaking local linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: repeat consumes local tk before break AND preserves outer tk across break.
		pBreakOK := makeProg(ir.FuncDecl{
			Name:    "break_ok_with_outer",
			Params:  []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}, {Name: "outer", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtRepeat, MaxIters: 3, Span: sp,
					Body: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
						{
							Kind: ir.StmtIf, Cond: ir.EVar("flag", ir.TBool(), sp),
							Then: []*ir.Stmt{
								{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
								{Kind: ir.StmtBreak, Span: sp},
							},
							Span: sp,
						},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					},
				}},
				Body: cancelVar("outer"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pBreakOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid repeat break consuming local tk and keeping outer tk alive, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: labeled break 'outer skips outer loop's unconsumed local tk1.
		pLabelLeak := makeProg(ir.FuncDecl{
			Name: "label_break_leak", Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtRepeat, Label: "outer", MaxIters: 2, Span: sp,
					Body: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk1", Type: tkT, Value: reqTicket(), Span: sp},
						{
							Kind: ir.StmtRepeat, Label: "inner", MaxIters: 2, Span: sp,
							Body: []*ir.Stmt{
								{Kind: ir.StmtLet, Name: "tk2", Type: tkT, Value: reqTicket(), Span: sp},
								{Kind: ir.StmtExpr, Expr: cancelVar("tk2"), Span: sp},
								{Kind: ir.StmtIf, Cond: ir.EVar("flag", ir.TBool(), sp), Then: []*ir.Stmt{{Kind: ir.StmtBreak, Label: "outer", Span: sp}}, Span: sp},
							},
						},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk1"), Span: sp},
					},
				}},
				Body: unitExpr(),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pLabelLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for labeled break 'outer leaking tk1, got valid=%v diags=%v", res.Valid, diags)
		}

		// Fold: fold_break leaking local tk rejected; consuming local tk before fold_break accepted.
		xsT := ir.TSeq(ir.TInt64(), 0, 4)
		pFoldLeak := makeProg(ir.FuncDecl{
			Name: "fold_break_leak", Params: []ir.ParamDecl{{Name: "xs", Type: xsT, Span: sp}},
			Return: ir.TInt64(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprFold, Target: ir.EVar("xs", xsT, sp), Init: ir.EInt(0, ir.TInt64(), sp),
				ElemVar: "x", AccVar: "acc", MaxSteps: 4, Type: ir.TInt64(), Span: sp,
				Step: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
						{
							Kind: ir.StmtIf,
							Cond: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpEq, Left: ir.EVar("x", ir.TInt64(), sp), Right: ir.EInt(0, ir.TInt64(), sp), Span: sp},
							Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EVar("acc", ir.TInt64(), sp), Span: sp}, Span: sp}},
							Span: sp,
						},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					},
					Body: &ir.Expr{Kind: ir.ExprFoldContinue, Value: ir.EVar("acc", ir.TInt64(), sp), Span: sp},
					Type: ir.TNever(), Span: sp,
				},
			},
		})
		if res, diags := ir.Verify(pFoldLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for fold_break leaking local linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		pFoldOK := makeProg(ir.FuncDecl{
			Name: "fold_break_ok", Params: []ir.ParamDecl{{Name: "xs", Type: xsT, Span: sp}},
			Return: ir.TInt64(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprFold, Target: ir.EVar("xs", xsT, sp), Init: ir.EInt(0, ir.TInt64(), sp),
				ElemVar: "x", AccVar: "acc", MaxSteps: 4, Type: ir.TInt64(), Span: sp,
				Step: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
						{
							Kind: ir.StmtIf,
							Cond: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpEq, Left: ir.EVar("x", ir.TInt64(), sp), Right: ir.EInt(0, ir.TInt64(), sp), Span: sp},
							Then: []*ir.Stmt{
								{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
								{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EVar("acc", ir.TInt64(), sp), Span: sp}, Span: sp},
							},
							Span: sp,
						},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					},
					Body: &ir.Expr{Kind: ir.ExprFoldContinue, Value: ir.EVar("acc", ir.TInt64(), sp), Span: sp},
					Type: ir.TNever(), Span: sp,
				},
			},
		})
		if res, diags := ir.Verify(pFoldOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid fold_break/fold_continue consuming local tk, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("retry_multi_attempt_rejects_outer_linear_and_single_attempt_allowed", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), "e")

		// Rejected: MaxAttempts=2 consumes outer linear tk.
		pRetryOuterBad := makeProg(ir.FuncDecl{
			Name: "retry_outer_bad", Params: []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind:        ir.ExprRetry,
				RetryPolicy: &ir.RetryPolicy{MaxAttempts: 2, IdempotentOnly: true, Backoff: ir.BackoffFixed},
				Body:        cancelVar("tk"),
				Type:        ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRetryOuterBad); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for retry(MaxAttempts=2) consuming outer linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: MaxAttempts=2 creates and consumes local tk inside retry; outer tk consumed outside.
		pRetryLocalOK := makeProg(ir.FuncDecl{
			Name: "retry_local_ok", Params: []ir.ParamDecl{{Name: "outer", Type: tkT, Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtExpr,
					Expr: &ir.Expr{
						Kind:        ir.ExprRetry,
						RetryPolicy: &ir.RetryPolicy{MaxAttempts: 2, IdempotentOnly: true, Backoff: ir.BackoffFixed},
						Body: &ir.Expr{
							Kind:  ir.ExprBlock,
							Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "local", Type: tkT, Value: reqTicket(), Span: sp}},
							Body:  cancelVar("local"),
							Type:  ir.TUnit(), Span: sp,
						},
						Type: ir.TUnit(), Span: sp,
					},
					Span: sp,
				}},
				Body: cancelVar("outer"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRetryLocalOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid retry(MaxAttempts=2) consuming local tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: MaxAttempts=1 consumes outer linear tk once.
		pRetrySingleOK := makeProg(ir.FuncDecl{
			Name: "retry_single_ok", Params: []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind:        ir.ExprRetry,
				RetryPolicy: &ir.RetryPolicy{MaxAttempts: 1, Backoff: ir.BackoffFixed},
				Body:        cancelVar("tk"),
				Type:        ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRetrySingleOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid retry(MaxAttempts=1) consuming outer tk once, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: MaxAttempts=1 consumes outer tk inside retry AND again after retry.
		pRetrySingleDouble := makeProg(ir.FuncDecl{
			Name: "retry_single_double", Params: []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtExpr,
					Expr: &ir.Expr{
						Kind:        ir.ExprRetry,
						RetryPolicy: &ir.RetryPolicy{MaxAttempts: 1, Backoff: ir.BackoffFixed},
						Body:        cancelVar("tk"),
						Type:        ir.TUnit(), Span: sp,
					},
					Span: sp,
				}},
				Body: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRetrySingleDouble); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-use after retry(MaxAttempts=1), got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("match_and_select_guards_forbid_outer_linear_and_affine_consumption", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), "e")
		chT := ir.TChannel(ir.TInt64(), 4)

		// Rejected: match guard consumes outer linear tk.
		pMatchLinearGuard := makeProg(ir.FuncDecl{
			Name:    "match_guard_linear_bad",
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Value: ir.EVar("x", ir.TInt64(), sp),
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EInt(0, ir.TInt64(), sp), Span: sp}, Guard: callSpend("tk"), Body: unitExpr(), Span: sp},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Body: cancelVar("tk"), Span: sp},
				},
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pMatchLinearGuard); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for match guard consuming outer linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: match guard consumes outer affine af.
		pMatchAffineGuard := makeProg(ir.FuncDecl{
			Name:    "match_guard_affine_bad",
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}, {Name: "af", Type: afT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Value: ir.EVar("x", ir.TInt64(), sp),
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EInt(0, ir.TInt64(), sp), Span: sp}, Guard: callSpendAf("af"), Body: unitExpr(), Span: sp},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Body: unitExpr(), Span: sp},
				},
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pMatchAffineGuard); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for match guard consuming outer affine af, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: match guard consumes pattern-bound linear binding t.
		optTkT := ir.TOption(tkT)
		pMatchPatLinearGuard := makeProg(ir.FuncDecl{
			Name:    "match_guard_pat_linear_bad",
			Params:  []ir.ParamDecl{{Name: "opt", Type: optTkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Value: ir.EVar("opt", optTkT, sp),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "t", Span: sp}}, Span: sp},
						Guard:   callSpend("t"),
						Body:    unitExpr(),
						Span:    sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "t", Span: sp}}, Span: sp},
						Body:    cancelVar("t"),
						Span:    sp,
					},
					{Pattern: &ir.Pattern{Kind: ir.PatNone, Span: sp}, Body: unitExpr(), Span: sp},
				},
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pMatchPatLinearGuard); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for match guard consuming pattern-bound linear t, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: match guard creates & consumes its own local linear binding, while arms consume outer tk.
		pMatchGuardLocalOK := makeProg(ir.FuncDecl{
			Name:    "match_guard_local_ok",
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Value: ir.EVar("x", ir.TInt64(), sp),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EInt(0, ir.TInt64(), sp), Span: sp},
						Guard: &ir.Expr{
							Kind:  ir.ExprBlock,
							Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "tmp", Type: tkT, Value: reqTicket(), Span: sp}},
							Body:  callSpend("tmp"),
							Type:  ir.TBool(), Span: sp,
						},
						Body: cancelVar("tk"),
						Span: sp,
					},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Body: cancelVar("tk"), Span: sp},
				},
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pMatchGuardLocalOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid match guard consuming only guard-local linear tmp, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: select guard consumes outer linear tk.
		pSelectGuardBad := makeProg(ir.FuncDecl{
			Name:    "select_guard_linear_bad",
			Params:  []ir.ParamDecl{{Name: "ch", Type: chT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprSelect,
				SelectArms: []ir.SelectArm{{
					Name: "a", Source: ir.EVar("ch", chT, sp), BindVar: "v",
					Guard: callSpend("tk"), Body: unitExpr(), Span: sp,
				}},
				Else: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pSelectGuardBad); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for select guard consuming outer linear tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: select guard uses pure reusable predicate and both arm/else consume outer tk.
		pSelectGuardOK := makeProg(ir.FuncDecl{
			Name:    "select_guard_ok",
			Params:  []ir.ParamDecl{{Name: "ch", Type: chT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprSelect,
				SelectArms: []ir.SelectArm{{
					Name: "a", Source: ir.EVar("ch", chT, sp), BindVar: "v",
					Guard: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpGt, Left: ir.EVar("v", ir.TInt64(), sp), Right: ir.EInt(0, ir.TInt64(), sp), Span: sp},
					Body:  cancelVar("tk"), Span: sp,
				}},
				Else: cancelVar("tk"),
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pSelectGuardOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid select with pure guard, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("short_circuit_and_or_linear_and_affine_branching", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait))
		params := []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}}

		// Rejected: flag && spend(tk) leaks tk when flag is false.
		pAndBad := makeProg(ir.FuncDecl{
			Name: "and_rhs_leak", Params: params, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpAnd, Left: ir.EVar("flag", ir.TBool(), sp), Right: callSpend("tk"), Type: ir.TBool(), Span: sp},
		})
		if res, diags := ir.Verify(pAndBad); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for flag && spend(tk), got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: flag || spend(tk) leaks tk when flag is true.
		pOrBad := makeProg(ir.FuncDecl{
			Name: "or_rhs_leak", Params: params, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpOr, Left: ir.EVar("flag", ir.TBool(), sp), Right: callSpend("tk"), Type: ir.TBool(), Span: sp},
		})
		if res, diags := ir.Verify(pOrBad); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for flag || spend(tk), got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: spend(tk) && flag consumes tk unconditionally on LHS.
		pAndLHSOK := makeProg(ir.FuncDecl{
			Name: "and_lhs_ok", Params: params, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpAnd, Left: callSpend("tk"), Right: ir.EVar("flag", ir.TBool(), sp), Type: ir.TBool(), Span: sp},
		})
		if res, diags := ir.Verify(pAndLHSOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid spend(tk) && flag, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: affine consumed once on RHS of && (0 or 1 times).
		afParams := []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}, {Name: "af", Type: afT, Span: sp}}
		pAndAffineOK := makeProg(ir.FuncDecl{
			Name: "and_affine_once_ok", Params: afParams, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpAnd, Left: ir.EVar("flag", ir.TBool(), sp), Right: callSpendAf("af"), Type: ir.TBool(), Span: sp},
		})
		if res, diags := ir.Verify(pAndAffineOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid flag && spend_af(af), got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: affine consumed on RHS of && then consumed again after &&.
		pAndAffineDouble := makeProg(ir.FuncDecl{
			Name: "and_affine_double_bad", Params: afParams, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "_", Value: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpAnd, Left: ir.EVar("flag", ir.TBool(), sp), Right: callSpendAf("af"), Type: ir.TBool(), Span: sp}, Span: sp}},
				Body:  callSpendAf("af"),
				Type:  ir.TBool(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pAndAffineDouble); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for second affine use after flag && spend_af(af), got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: RHS consumes tk and returns early, while short-circuit fallthrough consumes tk after &&.
		pAndDivergeOK := makeProg(ir.FuncDecl{
			Name: "and_rhs_diverge_ok", Params: params, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "_",
					Value: &ir.Expr{
						Kind: ir.ExprBinary, BinOp: ir.OpAnd,
						Left: ir.EVar("flag", ir.TBool(), sp),
						Right: &ir.Expr{
							Kind:  ir.ExprBlock,
							Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
							Body:  &ir.Expr{Kind: ir.ExprReturn, Value: ir.EBool(true, sp), Span: sp},
							Type:  ir.TNever(), Span: sp,
						},
						Type: ir.TBool(), Span: sp,
					},
					Span: sp,
				}},
				Body: callSpend("tk"),
				Type: ir.TBool(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pAndDivergeOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid diverging && RHS consuming tk before return + fallthrough spend(tk), got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("race_and_quorum_diverging_branches_preserve_post_checks", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), "e")
		params := []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}}
		ret0 := &ir.Expr{Kind: ir.ExprReturn, Value: ir.EInt(0, ir.TInt64(), sp), Type: ir.TNever(), Span: sp}

		// Rejected: race with one returning branch must still catch unconsumed tk declared afterward.
		pRaceLeak := makeProg(ir.FuncDecl{
			Name: "race_branch_ret_leak", Params: params, Return: ir.TInt64(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "v",
						Value: &ir.Expr{
							Kind: ir.ExprRace,
							Branches: []ir.ConcurrentBranch{
								{Name: "b", Expr: ir.EVar("x", ir.TInt64(), sp), Span: sp},
								{Name: "a", Expr: ret0, Span: sp},
							},
							Type: ir.TInt64(), Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
				},
				Body: ir.EVar("v", ir.TInt64(), sp),
				Type: ir.TInt64(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRaceLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for unconsumed tk after race with returning branch, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: consuming tk before returning v passes.
		pRaceOK := makeProg(ir.FuncDecl{
			Name: "race_branch_ret_ok", Params: params, Return: ir.TInt64(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "v",
						Value: &ir.Expr{
							Kind: ir.ExprRace,
							Branches: []ir.ConcurrentBranch{
								{Name: "b", Expr: ir.EVar("x", ir.TInt64(), sp), Span: sp},
								{Name: "a", Expr: ret0, Span: sp},
							},
							Type: ir.TInt64(), Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				},
				Body: ir.EVar("v", ir.TInt64(), sp),
				Type: ir.TInt64(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRaceOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid race with returning branch when tk is consumed, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: race where EVERY branch diverges sets diverged=true.
		pRaceAllDiverge := makeProg(ir.FuncDecl{
			Name: "race_all_diverge_ok", Params: params, Return: ir.TInt64(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprRace,
				Branches: []ir.ConcurrentBranch{
					{Name: "a", Expr: ret0, Span: sp},
					{Name: "b", Expr: &ir.Expr{Kind: ir.ExprReturn, Value: ir.EInt(1, ir.TInt64(), sp), Type: ir.TNever(), Span: sp}, Span: sp},
				},
				Type: ir.TNever(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRaceAllDiverge); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid race where every branch returns, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: quorum with returning branch(es) NEVER suppresses post-quorum leak checks (even when Result wraps failure).
		qResT := ir.TResult(ir.TSeq(ir.TInt64(), 1, 2), ir.TUtf8(0, 32))
		qRetRes := &ir.Expr{
			Kind: ir.ExprReturn,
			Value: &ir.Expr{
				Kind:  ir.ExprResultOk,
				Value: &ir.Expr{Kind: ir.ExprSeqLit, Args: []*ir.Expr{ir.EInt(0, ir.TInt64(), sp)}, Type: ir.TSeq(ir.TInt64(), 1, 2), Span: sp},
				Type:  qResT, Span: sp,
			},
			Type: ir.TNever(), Span: sp,
		}
		pQuorumLeak := makeProg(ir.FuncDecl{
			Name: "quorum_branch_ret_leak", Params: params, Return: qResT, Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: qResT,
						Value: &ir.Expr{
							Kind: ir.ExprQuorum, Quorum: 1,
							Branches: []ir.ConcurrentBranch{
								{Name: "b", Expr: ir.EVar("x", ir.TInt64(), sp), Span: sp},
								{Name: "a", Expr: qRetRes, Span: sp},
							},
							Type: qResT, Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
				},
				Body: ir.EVar("q", qResT, sp),
				Type: qResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pQuorumLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for unconsumed tk after quorum with returning branch, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected even if ALL quorum branches return (since Result quorum falls through with Result::Err).
		pQuorumAllRetLeak := makeProg(ir.FuncDecl{
			Name: "quorum_all_ret_leak", Params: params, Return: qResT, Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: qResT,
						Value: &ir.Expr{
							Kind: ir.ExprQuorum, Quorum: 1,
							Branches: []ir.ConcurrentBranch{
								{Name: "a", Expr: qRetRes, Span: sp},
								{Name: "b", Expr: qRetRes, Span: sp},
							},
							Type: qResT, Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
				},
				Body: ir.EVar("q", qResT, sp),
				Type: qResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pQuorumAllRetLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for unconsumed tk after quorum where all branches return, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: quorum with returning branch + cancel(tk) passes.
		pQuorumOK := makeProg(ir.FuncDecl{
			Name: "quorum_branch_ret_ok", Params: params, Return: qResT, Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: qResT,
						Value: &ir.Expr{
							Kind: ir.ExprQuorum, Quorum: 1,
							Branches: []ir.ConcurrentBranch{
								{Name: "a", Expr: qRetRes, Span: sp},
								{Name: "b", Expr: ir.EVar("x", ir.TInt64(), sp), Span: sp},
							},
							Type: qResT, Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				},
				Body: ir.EVar("q", qResT, sp),
				Type: qResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pQuorumOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid quorum with returning branch when tk is consumed, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: repeat loop with race/break in one branch still catches unconsumed tk later in loop.
		pLoopRaceBreakLeak := makeProg(ir.FuncDecl{
			Name: "repeat_race_break_leak", Params: params, Return: ir.TInt64(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprRepeat, MaxIters: 2, Type: ir.TInt64(), Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtLet, Name: "v",
							Value: &ir.Expr{
								Kind: ir.ExprRace,
								Branches: []ir.ConcurrentBranch{
									{Name: "b", Expr: ir.EVar("x", ir.TInt64(), sp), Span: sp},
									{Name: "a", Expr: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EInt(0, ir.TInt64(), sp), Type: ir.TNever(), Span: sp}, Span: sp},
								},
								Type: ir.TInt64(), Span: sp,
							},
							Span: sp,
						},
						{Kind: ir.StmtLet, Name: "tk", Type: tkT, Value: reqTicket(), Span: sp},
					},
					Body: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("v", ir.TInt64(), sp), Type: ir.TNever(), Span: sp},
					Type: ir.TNever(), Span: sp,
				},
			},
		})
		if res, diags := ir.Verify(pLoopRaceBreakLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for unconsumed tk after race with break in repeat loop, got valid=%v diags=%v", res.Valid, diags)
		}

		// Rejected: two race branches consuming the same outer linear tk still fails.
		pRaceDoubleUse := makeProg(ir.FuncDecl{
			Name: "race_double_use_bad", Params: []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprRace,
				Branches: []ir.ConcurrentBranch{
					{Name: "a", Expr: cancelVar("tk"), Span: sp},
					{Name: "b", Expr: cancelVar("tk"), Span: sp},
				},
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pRaceDoubleUse); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double consumption across race branches, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("multi_branch_race_and_quorum_reject_outer_linear_consumption", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), "e")
		tkParam := []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}}
		afParam := []ir.ParamDecl{{Name: "af", Type: afT, Span: sp}}

		// Rejected: multi-branch race consuming outer linear tk in either branch order.
		for _, tc := range []struct {
			name     string
			branches []ir.ConcurrentBranch
		}{
			{
				name: "race_fast_unit_slow_cancel",
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: cancelVar("tk"), Span: sp},
				},
			},
			{
				name: "race_slow_cancel_fast_unit",
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: cancelVar("tk"), Span: sp},
					{Name: "fast", Expr: unitExpr(), Span: sp},
				},
			},
			{
				name: "race_shadow_after_outer_consume",
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{
						Name: "slow",
						Expr: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
								{Kind: ir.StmtLet, Name: "tk", Type: ir.TInt64(), Value: ir.EInt(1, ir.TInt64(), sp), Span: sp},
							},
							Body: unitExpr(), Type: ir.TUnit(), Span: sp,
						},
						Span: sp,
					},
				},
			},
		} {
			pRaceBad := makeProg(ir.FuncDecl{
				Name: tc.name, Params: tkParam, Return: ir.TUnit(), Effects: effs, Span: sp,
				Body: &ir.Expr{Kind: ir.ExprRace, Branches: tc.branches, Type: ir.TUnit(), Span: sp},
			})
			if res, diags := ir.Verify(pRaceBad); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for %s, got valid=%v diags=%v", tc.name, res.Valid, diags)
			}
		}

		// Rejected: multi-branch quorum consuming outer linear tk in either branch order.
		qUnitT := ir.TSeq(ir.TUnit(), 1, 2)
		for _, tc := range []struct {
			name     string
			branches []ir.ConcurrentBranch
		}{
			{
				name: "quorum_fast_unit_slow_cancel",
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: cancelVar("tk"), Span: sp},
				},
			},
			{
				name: "quorum_slow_cancel_fast_unit",
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: cancelVar("tk"), Span: sp},
					{Name: "fast", Expr: unitExpr(), Span: sp},
				},
			},
		} {
			pQuorumBad := makeProg(ir.FuncDecl{
				Name: tc.name, Params: tkParam, Return: qUnitT, Effects: effs, Span: sp,
				Body: &ir.Expr{Kind: ir.ExprQuorum, Quorum: 1, Branches: tc.branches, Type: qUnitT, Span: sp},
			})
			if res, diags := ir.Verify(pQuorumBad); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for %s, got valid=%v diags=%v", tc.name, res.Valid, diags)
			}
		}

		// Accepted: single-branch non-diverging race and quorum may consume outer linear tk.
		pSingleRaceOK := makeProg(ir.FuncDecl{
			Name: "single_race_ok", Params: tkParam, Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind:     ir.ExprRace,
				Branches: []ir.ConcurrentBranch{{Name: "only", Expr: cancelVar("tk"), Span: sp}},
				Type:     ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pSingleRaceOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid single-branch non-diverging race consuming outer tk, got valid=%v diags=%v", res.Valid, diags)
		}

		pSingleQuorumOK := makeProg(ir.FuncDecl{
			Name: "single_quorum_ok", Params: tkParam, Return: ir.TSeq(ir.TUnit(), 1, 1), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprQuorum, Quorum: 1,
				Branches: []ir.ConcurrentBranch{{Name: "only", Expr: cancelVar("tk"), Span: sp}},
				Type:     ir.TSeq(ir.TUnit(), 1, 1), Span: sp,
			},
		})
		if res, diags := ir.Verify(pSingleQuorumOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid single-branch non-diverging quorum consuming outer tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: multi-branch race consuming branch-local linear binding while outer tk is consumed afterward.
		pMultiLocalOK := makeProg(ir.FuncDecl{
			Name: "multi_race_local_ok", Params: tkParam, Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "_",
					Value: &ir.Expr{
						Kind: ir.ExprRace,
						Branches: []ir.ConcurrentBranch{
							{Name: "fast", Expr: unitExpr(), Span: sp},
							{
								Name: "slow",
								Expr: &ir.Expr{
									Kind:  ir.ExprBlock,
									Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "loc", Type: tkT, Value: reqTicket(), Span: sp}},
									Body:  cancelVar("loc"), Type: ir.TUnit(), Span: sp,
								},
								Span: sp,
							},
						},
						Type: ir.TUnit(), Span: sp,
					},
					Span: sp,
				}},
				Body: cancelVar("tk"), Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pMultiLocalOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid multi-branch race with branch-local linear and post-race outer cancel, got valid=%v diags=%v", res.Valid, diags)
		}

		// Accepted: multi-branch race consuming outer UseAffine in one branch; rejected if consumed again afterward.
		pAffineOnceOK := makeProg(ir.FuncDecl{
			Name: "multi_race_affine_once_ok", Params: afParam, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprRace,
				Branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: ir.EBool(true, sp), Span: sp},
					{Name: "slow", Expr: callSpendAf("af"), Span: sp},
				},
				Type: ir.TBool(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pAffineOnceOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid multi-branch race consuming outer affine once, got valid=%v diags=%v", res.Valid, diags)
		}

		pAffineDoubleBad := makeProg(ir.FuncDecl{
			Name: "multi_race_affine_post_use_bad", Params: afParam, Return: ir.TBool(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "_",
					Value: &ir.Expr{
						Kind: ir.ExprRace,
						Branches: []ir.ConcurrentBranch{
							{Name: "fast", Expr: ir.EBool(true, sp), Span: sp},
							{Name: "slow", Expr: callSpendAf("af"), Span: sp},
						},
						Type: ir.TBool(), Span: sp,
					},
					Span: sp,
				}},
				Body: callSpendAf("af"), Type: ir.TBool(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pAffineDoubleBad); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for reusing outer affine after multi-branch race, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("single_branch_diverging_quorum_outer_linear_and_affine", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), "e")
		q1ResT := ir.TResult(ir.TSeq(ir.TInt64(), 1, 1), ir.TUtf8(0, 32))
		q1Ret := &ir.Expr{
			Kind: ir.ExprReturn,
			Value: &ir.Expr{
				Kind:  ir.ExprResultOk,
				Value: &ir.Expr{Kind: ir.ExprSeqLit, Args: []*ir.Expr{ir.EInt(0, ir.TInt64(), sp)}, Type: ir.TSeq(ir.TInt64(), 1, 1), Span: sp},
				Type:  q1ResT, Span: sp,
			},
			Type: ir.TNever(), Span: sp,
		}
		directCancelRet := &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}},
			Body:  q1Ret,
			Type:  ir.TNever(), Span: sp,
		}
		branchedCancelRet := &ir.Expr{
			Kind: ir.ExprIf,
			Cond: ir.EVar("c", ir.TBool(), sp),
			Then: directCancelRet,
			Else: directCancelRet,
			Type: ir.TNever(), Span: sp,
		}

		// Direct diverging branch: double-consume after Result-typed single-branch quorum must fail; single-consume must pass.
		pDirectDouble := makeProg(ir.FuncDecl{
			Name:    "single_quorum_direct_double_bad",
			Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: q1ResT,
						Value: &ir.Expr{Kind: ir.ExprQuorum, Quorum: 1, Branches: []ir.ConcurrentBranch{{Name: "only", Expr: directCancelRet, Span: sp}}, Type: q1ResT, Span: sp},
						Span:  sp,
					},
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pDirectDouble); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-consume after single-branch diverging quorum, got valid=%v diags=%v", res.Valid, diags)
		}

		pDirectOK := makeProg(ir.FuncDecl{
			Name:    "single_quorum_direct_ok",
			Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "q", Type: q1ResT,
					Value: &ir.Expr{Kind: ir.ExprQuorum, Quorum: 1, Branches: []ir.ConcurrentBranch{{Name: "only", Expr: directCancelRet, Span: sp}}, Type: q1ResT, Span: sp},
					Span:  sp,
				}},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pDirectOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid single-branch diverging quorum without second cancel, got valid=%v diags=%v", res.Valid, diags)
		}

		// Branched if/else where both arms cancel tk and return: double-consume after quorum must fail; single-consume must pass.
		pBranchedDouble := makeProg(ir.FuncDecl{
			Name:    "single_quorum_branched_double_bad",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: q1ResT,
						Value: &ir.Expr{Kind: ir.ExprQuorum, Quorum: 1, Branches: []ir.ConcurrentBranch{{Name: "only", Expr: branchedCancelRet, Span: sp}}, Type: q1ResT, Span: sp},
						Span:  sp,
					},
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pBranchedDouble); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for double-consume after branched diverging single-branch quorum, got valid=%v diags=%v", res.Valid, diags)
		}

		pBranchedOK := makeProg(ir.FuncDecl{
			Name:    "single_quorum_branched_ok",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtLet, Name: "q", Type: q1ResT,
					Value: &ir.Expr{Kind: ir.ExprQuorum, Quorum: 1, Branches: []ir.ConcurrentBranch{{Name: "only", Expr: branchedCancelRet, Span: sp}}, Type: q1ResT, Span: sp},
					Span:  sp,
				}},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pBranchedOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid branched diverging single-branch quorum without second cancel, got valid=%v diags=%v", res.Valid, diags)
		}

		// Inside a repeat loop: single-branch quorum breaking out must NOT mark outer-loop tk (loopDepth=0) consumed.
		pLoopOuterOK := makeProg(ir.FuncDecl{
			Name:    "single_quorum_loop_outer_ok",
			Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtRepeat, MaxIters: 2, Span: sp,
					Body: []*ir.Stmt{
						{
							Kind: ir.StmtLet, Name: "_", Type: q1ResT,
							Value: &ir.Expr{
								Kind: ir.ExprQuorum, Quorum: 1,
								Branches: []ir.ConcurrentBranch{{Name: "only", Expr: &ir.Expr{Kind: ir.ExprBreak, Value: unitExpr(), Type: ir.TNever(), Span: sp}, Span: sp}},
								Type:     q1ResT, Span: sp,
							},
							Span: sp,
						},
						{Kind: ir.StmtBreak, Span: sp},
					},
				}},
				Body: cancelVar("tk"), Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pLoopOuterOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid repeat with single-branch quorum break leaving outer tk alive, got valid=%v diags=%v", res.Valid, diags)
		}

		pLoopOuterLeak := makeProg(ir.FuncDecl{
			Name:    "single_quorum_loop_outer_leak_bad",
			Params:  []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TUnit(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtRepeat, MaxIters: 2, Span: sp,
					Body: []*ir.Stmt{
						{
							Kind: ir.StmtLet, Name: "_", Type: q1ResT,
							Value: &ir.Expr{
								Kind: ir.ExprQuorum, Quorum: 1,
								Branches: []ir.ConcurrentBranch{{Name: "only", Expr: &ir.Expr{Kind: ir.ExprBreak, Value: unitExpr(), Type: ir.TNever(), Span: sp}, Span: sp}},
								Type:     q1ResT, Span: sp,
							},
							Span: sp,
						},
						{Kind: ir.StmtBreak, Span: sp},
					},
				}},
				Body: unitExpr(), Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pLoopOuterLeak); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for leaked outer tk after repeat with single-branch quorum break, got valid=%v diags=%v", res.Valid, diags)
		}

		// Branched diverging single-branch quorum consuming outer UseAffine in diverging arms must reject post-quorum reuse.
		spendAfRet := &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp}},
			Body:  q1Ret,
			Type:  ir.TNever(), Span: sp,
		}
		pBranchedAffineDouble := makeProg(ir.FuncDecl{
			Name:    "single_quorum_branched_affine_double_bad",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "af", Type: afT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: q1ResT,
						Value: &ir.Expr{
							Kind: ir.ExprQuorum, Quorum: 1,
							Branches: []ir.ConcurrentBranch{{
								Name: "only",
								Expr: &ir.Expr{Kind: ir.ExprIf, Cond: ir.EVar("c", ir.TBool(), sp), Then: spendAfRet, Else: q1Ret, Type: ir.TNever(), Span: sp},
								Span: sp,
							}},
							Type: q1ResT, Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
				},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pBranchedAffineDouble); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for reusing outer affine after branched diverging single-branch quorum, got valid=%v diags=%v", res.Valid, diags)
		}
	})

	t.Run("multi_branch_race_quorum_mut_reassignment_linear_and_affine", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), "e")
		reassignTk := &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtAssign, Name: "tk", Value: reqTicket(), Span: sp}},
			Body:  unitExpr(), Type: ir.TUnit(), Span: sp,
		}
		qUnitT := ir.TSeq(ir.TUnit(), 1, 2)

		// Negative: multi-branch race/quorum reassigning already-consumed mut UseLinear in both branch orders,
		// with post-use, without post-use (leak), and with sibling read.
		for _, tc := range []struct {
			name     string
			kind     ir.ExprKind
			branches []ir.ConcurrentBranch
			postExpr *ir.Expr
		}{
			{
				name: "race_mut_linear_fast_then_slow_post_cancel",
				kind: ir.ExprRace,
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: reassignTk, Span: sp},
				},
				postExpr: cancelVar("tk"),
			},
			{
				name: "race_mut_linear_slow_then_fast_post_cancel",
				kind: ir.ExprRace,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignTk, Span: sp},
					{Name: "fast", Expr: unitExpr(), Span: sp},
				},
				postExpr: cancelVar("tk"),
			},
			{
				name: "race_mut_linear_slow_then_fast_sibling_cancel",
				kind: ir.ExprRace,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignTk, Span: sp},
					{Name: "fast", Expr: cancelVar("tk"), Span: sp},
				},
				postExpr: unitExpr(),
			},
			{
				name: "race_mut_linear_no_post_cancel_leaks",
				kind: ir.ExprRace,
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: reassignTk, Span: sp},
				},
				postExpr: unitExpr(),
			},
			{
				name: "quorum_mut_linear_fast_then_slow_post_cancel",
				kind: ir.ExprQuorum,
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: reassignTk, Span: sp},
				},
				postExpr: cancelVar("tk"),
			},
			{
				name: "quorum_mut_linear_slow_then_fast_post_cancel",
				kind: ir.ExprQuorum,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignTk, Span: sp},
					{Name: "fast", Expr: unitExpr(), Span: sp},
				},
				postExpr: cancelVar("tk"),
			},
			{
				name: "quorum_mut_linear_slow_then_fast_sibling_cancel",
				kind: ir.ExprQuorum,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignTk, Span: sp},
					{Name: "fast", Expr: cancelVar("tk"), Span: sp},
				},
				postExpr: unitExpr(),
			},
		} {
			concExpr := &ir.Expr{Kind: tc.kind, Branches: tc.branches, Type: ir.TUnit(), Span: sp}
			if tc.kind == ir.ExprQuorum {
				concExpr.Quorum = 1
				concExpr.Type = qUnitT
			}
			pBad := makeProg(ir.FuncDecl{
				Name: tc.name, Return: ir.TUnit(), Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Mutable: true, Type: tkT, Value: reqTicket(), Span: sp},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
						{Kind: ir.StmtLet, Name: "_", Value: concExpr, Span: sp},
					},
					Body: tc.postExpr, Type: ir.TUnit(), Span: sp,
				},
			})
			if res, diags := ir.Verify(pBad); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for %s, got valid=%v diags=%v", tc.name, res.Valid, diags)
			}
		}

		// Positive: single-branch non-diverging race & quorum may reassign consumed mut UseLinear, then consume after.
		for _, kind := range []ir.ExprKind{ir.ExprRace, ir.ExprQuorum} {
			concExpr := &ir.Expr{Kind: kind, Branches: []ir.ConcurrentBranch{{Name: "only", Expr: reassignTk, Span: sp}}, Type: ir.TUnit(), Span: sp}
			if kind == ir.ExprQuorum {
				concExpr.Quorum = 1
				concExpr.Type = ir.TSeq(ir.TUnit(), 1, 1)
			}
			pSingleOK := makeProg(ir.FuncDecl{
				Name: "single_mut_reassign_ok_" + string(kind), Return: ir.TUnit(), Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Mutable: true, Type: tkT, Value: reqTicket(), Span: sp},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
						{Kind: ir.StmtLet, Name: "_", Value: concExpr, Span: sp},
					},
					Body: cancelVar("tk"), Type: ir.TUnit(), Span: sp,
				},
			})
			if res, diags := ir.Verify(pSingleOK); !res.Valid || diags.HasErrors() {
				t.Fatalf("expected valid single-branch %s mut reassignment, got valid=%v diags=%v", kind, res.Valid, diags)
			}
		}

		// Positive: shadowing an already-consumed outer linear binding inside multi-branch race stays valid.
		pShadowConsumedOK := makeProg(ir.FuncDecl{
			Name: "multi_race_shadow_consumed_ok", Params: []ir.ParamDecl{{Name: "tk", Type: tkT, Span: sp}},
			Return: ir.TUnit(), Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				},
				Body: &ir.Expr{
					Kind: ir.ExprRace,
					Branches: []ir.ConcurrentBranch{
						{Name: "fast", Expr: unitExpr(), Span: sp},
						{
							Name: "slow",
							Expr: &ir.Expr{
								Kind:  ir.ExprBlock,
								Stmts: []*ir.Stmt{{Kind: ir.StmtLet, Name: "tk", Type: ir.TInt64(), Value: ir.EInt(1, ir.TInt64(), sp), Span: sp}},
								Body:  unitExpr(), Type: ir.TUnit(), Span: sp,
							},
							Span: sp,
						},
					},
					Type: ir.TUnit(), Span: sp,
				},
				Type: ir.TUnit(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pShadowConsumedOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid multi-branch race shadowing already-consumed tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Negative: multi-branch race/quorum reassigning already-consumed mut UseAffine must NOT clear consumed=true
		// for sibling branches or post-expr reads (both branch orders).
		afParams := []ir.ParamDecl{{Name: "a1", Type: afT, Span: sp}, {Name: "a2", Type: afT, Span: sp}}
		reassignAf := &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtAssign, Name: "af", Value: ir.EVar("a2", afT, sp), Span: sp}},
			Body:  unitExpr(), Type: ir.TUnit(), Span: sp,
		}
		spendAfUnit := &ir.Expr{
			Kind:  ir.ExprBlock,
			Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp}},
			Body:  unitExpr(), Type: ir.TUnit(), Span: sp,
		}
		for _, tc := range []struct {
			name     string
			kind     ir.ExprKind
			branches []ir.ConcurrentBranch
			postExpr *ir.Expr
		}{
			{
				name: "race_mut_affine_fast_then_slow_post_use",
				kind: ir.ExprRace,
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: reassignAf, Span: sp},
				},
				postExpr: spendAfUnit,
			},
			{
				name: "race_mut_affine_slow_then_fast_post_use",
				kind: ir.ExprRace,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignAf, Span: sp},
					{Name: "fast", Expr: unitExpr(), Span: sp},
				},
				postExpr: spendAfUnit,
			},
			{
				name: "race_mut_affine_slow_then_fast_sibling_use",
				kind: ir.ExprRace,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignAf, Span: sp},
					{Name: "fast", Expr: spendAfUnit, Span: sp},
				},
				postExpr: unitExpr(),
			},
			{
				name: "quorum_mut_affine_fast_then_slow_post_use",
				kind: ir.ExprQuorum,
				branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: reassignAf, Span: sp},
				},
				postExpr: spendAfUnit,
			},
			{
				name: "quorum_mut_affine_slow_then_fast_post_use",
				kind: ir.ExprQuorum,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignAf, Span: sp},
					{Name: "fast", Expr: unitExpr(), Span: sp},
				},
				postExpr: spendAfUnit,
			},
			{
				name: "quorum_mut_affine_slow_then_fast_sibling_use",
				kind: ir.ExprQuorum,
				branches: []ir.ConcurrentBranch{
					{Name: "slow", Expr: reassignAf, Span: sp},
					{Name: "fast", Expr: spendAfUnit, Span: sp},
				},
				postExpr: unitExpr(),
			},
		} {
			concExpr := &ir.Expr{Kind: tc.kind, Branches: tc.branches, Type: ir.TUnit(), Span: sp}
			if tc.kind == ir.ExprQuorum {
				concExpr.Quorum = 1
				concExpr.Type = qUnitT
			}
			pAfBad := makeProg(ir.FuncDecl{
				Name: tc.name, Params: afParams, Return: ir.TUnit(), Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "af", Mutable: true, Type: afT, Value: ir.EVar("a1", afT, sp), Span: sp},
						{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
						{Kind: ir.StmtLet, Name: "_", Value: concExpr, Span: sp},
					},
					Body: tc.postExpr, Type: ir.TUnit(), Span: sp,
				},
			})
			if res, diags := ir.Verify(pAfBad); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for %s, got valid=%v diags=%v", tc.name, res.Valid, diags)
			}
		}

		// Negative (Hole #3): reassigning outer mut UseAffine inside multi-branch race/quorum is rejected even without post-use.
		for _, kind := range []ir.ExprKind{ir.ExprRace, ir.ExprQuorum} {
			concExpr := &ir.Expr{
				Kind: kind,
				Branches: []ir.ConcurrentBranch{
					{Name: "fast", Expr: unitExpr(), Span: sp},
					{Name: "slow", Expr: reassignAf, Span: sp},
				},
				Type: ir.TUnit(), Span: sp,
			}
			if kind == ir.ExprQuorum {
				concExpr.Quorum = 1
				concExpr.Type = qUnitT
			}
			pAfReassignBad := makeProg(ir.FuncDecl{
				Name: "multi_" + string(kind) + "_mut_affine_reassign_no_post_use_bad", Params: afParams, Return: ir.TUnit(), Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "af", Mutable: true, Type: afT, Value: ir.EVar("a1", afT, sp), Span: sp},
						{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
						{Kind: ir.StmtLet, Name: "_", Value: concExpr, Span: sp},
					},
					Body: unitExpr(), Type: ir.TUnit(), Span: sp,
				},
			})
			if res, diags := ir.Verify(pAfReassignBad); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for multi-branch %s outer mut affine reassignment, got valid=%v diags=%v", kind, res.Valid, diags)
			}
		}

		// Positive: single-branch race & quorum may reassign outer mut UseAffine (both consumed and unconsumed roundtrip).
		for _, kind := range []ir.ExprKind{ir.ExprRace, ir.ExprQuorum} {
			concExpr := &ir.Expr{Kind: kind, Branches: []ir.ConcurrentBranch{{Name: "only", Expr: reassignAf, Span: sp}}, Type: ir.TUnit(), Span: sp}
			if kind == ir.ExprQuorum {
				concExpr.Quorum = 1
				concExpr.Type = ir.TSeq(ir.TUnit(), 1, 1)
			}
			pSingleAfOK := makeProg(ir.FuncDecl{
				Name: "single_" + string(kind) + "_mut_affine_reassign_ok", Params: afParams, Return: ir.TUnit(), Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "af", Mutable: true, Type: afT, Value: ir.EVar("a1", afT, sp), Span: sp},
						{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
						{Kind: ir.StmtLet, Name: "_", Value: concExpr, Span: sp},
					},
					Body: spendAfUnit, Type: ir.TUnit(), Span: sp,
				},
			})
			if res, diags := ir.Verify(pSingleAfOK); !res.Valid || diags.HasErrors() {
				t.Fatalf("expected valid single-branch %s mut affine reassignment, got valid=%v diags=%v", kind, res.Valid, diags)
			}
		}
	})

	t.Run("gen2_diverging_match_select_concurrent_and_roundtrip_mut", func(t *testing.T) {
		effs := ir.NewEffectRow(string(ir.EffAwait), string(ir.EffClock), "e")
		q1ResT := ir.TResult(ir.TSeq(ir.TInt64(), 1, 1), ir.TUtf8(0, 32))
		q2ResT := ir.TResult(ir.TSeq(ir.TInt64(), 1, 2), ir.TUtf8(0, 32))
		chT := ir.TChannel(ir.TInt64(), 4)
		retOk := func(resT *ir.Type, v int64) *ir.Expr {
			seqT := resT.Elem
			return &ir.Expr{
				Kind: ir.ExprReturn,
				Value: &ir.Expr{
					Kind:  ir.ExprResultOk,
					Value: &ir.Expr{Kind: ir.ExprSeqLit, Args: []*ir.Expr{ir.EInt(v, ir.TInt64(), sp)}, Type: seqT, Span: sp},
					Type:  resT, Span: sp,
				},
				Type: ir.TNever(), Span: sp,
			}
		}
		retInt := func(v int64) *ir.Expr {
			return &ir.Expr{Kind: ir.ExprReturn, Value: ir.EInt(v, ir.TInt64(), sp), Type: ir.TNever(), Span: sp}
		}
		spendAfThen := func(body *ir.Expr) *ir.Expr {
			return &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp}},
				Body:  body, Type: body.Type, Span: sp,
			}
		}
		cancelTkThen := func(name string, body *ir.Expr) *ir.Expr {
			return &ir.Expr{
				Kind:  ir.ExprBlock,
				Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar(name), Span: sp}},
				Body:  body, Type: body.Type, Span: sp,
			}
		}

		// Hole #1: All-diverging ExprMatch & ExprSelect consuming outer UseAffine inside single-branch Result quorum
		// must propagate consumption so post-quorum reuse is rejected.
		allDivMatch := &ir.Expr{
			Kind:   ir.ExprMatch,
			Target: ir.EVar("c", ir.TBool(), sp),
			Arms: []ir.MatchArm{
				{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(true, sp), Span: sp}, Body: spendAfThen(retOk(q1ResT, 1)), Span: sp},
				{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(false, sp), Span: sp}, Body: retOk(q1ResT, 2), Span: sp},
			},
			Type: ir.TNever(), Span: sp,
		}
		allDivSelect := &ir.Expr{
			Kind: ir.ExprSelect,
			SelectArms: []ir.SelectArm{
				{Name: "a", Source: ir.EVar("ch", chT, sp), BindVar: "v", Body: spendAfThen(retOk(q1ResT, 1)), Span: sp},
			},
			Else: retOk(q1ResT, 2),
			Type: ir.TNever(), Span: sp,
		}
		for _, tc := range []struct {
			name string
			body *ir.Expr
		}{
			{"single_quorum_all_div_match_affine_post_use_bad", allDivMatch},
			{"single_quorum_all_div_select_affine_post_use_bad", allDivSelect},
		} {
			p := makeProg(ir.FuncDecl{
				Name:    tc.name,
				Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "ch", Type: chT, Span: sp}, {Name: "af", Type: afT, Span: sp}},
				Return:  q1ResT,
				Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtLet, Name: "q", Type: q1ResT,
							Value: &ir.Expr{
								Kind:     ir.ExprQuorum,
								Quorum:   1,
								Branches: []ir.ConcurrentBranch{{Name: "only", Expr: tc.body, Span: sp}},
								Type:     q1ResT, Span: sp,
							},
							Span: sp,
						},
						{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
					},
					Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
				},
			})
			if res, diags := ir.Verify(p); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for %s, got valid=%v diags=%v", tc.name, res.Valid, diags)
			}
		}

		// Hole #1 (unreachable StmtAssign after return inside single-branch Result quorum must NOT clear consumed).
		pUnreachReassign := makeProg(ir.FuncDecl{
			Name:    "single_quorum_unreachable_assign_after_return_bad",
			Params:  []ir.ParamDecl{{Name: "a1", Type: afT, Span: sp}, {Name: "a2", Type: afT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "af", Mutable: true, Type: afT, Value: ir.EVar("a1", afT, sp), Span: sp},
					{
						Kind: ir.StmtLet, Name: "q", Type: q1ResT,
						Value: &ir.Expr{
							Kind:   ir.ExprQuorum,
							Quorum: 1,
							Branches: []ir.ConcurrentBranch{{
								Name: "only",
								Expr: &ir.Expr{
									Kind: ir.ExprBlock,
									Stmts: []*ir.Stmt{
										{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
										{Kind: ir.StmtReturn, Value: retOk(q1ResT, 1).Value, Span: sp},
										{Kind: ir.StmtAssign, Name: "af", Value: ir.EVar("a2", afT, sp), Span: sp},
									},
									Body: ir.EInt(0, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
								},
								Span: sp,
							}},
							Type: q1ResT, Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
				},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pUnreachReassign); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for unreachable StmtAssign after return inside quorum, got valid=%v diags=%v", res.Valid, diags)
		}

		// Hole #2: Mixed diverging/non-diverging ExprIf, StmtIf, ExprMatch, ExprSelect, OpAnd, and ExprDeadline(Else)
		// inside single-branch Result quorum, multi-branch quorum, and multi-branch race must reject outer UseLinear/UseAffine.
		makeMixedLinear := func(kind string, ret *ir.Expr) *ir.Expr {
			switch kind {
			case "expr_if":
				return &ir.Expr{Kind: ir.ExprIf, Cond: ir.EVar("c", ir.TBool(), sp), Then: cancelTkThen("tk", ret), Else: ir.EInt(7, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}
			case "stmt_if":
				return &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{{
						Kind: ir.StmtIf, Cond: ir.EVar("c", ir.TBool(), sp),
						Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp}, {Kind: ir.StmtReturn, Value: ret.Value, Span: sp}},
						Span: sp,
					}},
					Body: ir.EInt(7, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
				}
			case "match":
				return &ir.Expr{
					Kind:   ir.ExprMatch,
					Target: ir.EVar("c", ir.TBool(), sp),
					Arms: []ir.MatchArm{
						{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(true, sp), Span: sp}, Body: cancelTkThen("tk", ret), Span: sp},
						{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EBool(false, sp), Span: sp}, Body: ir.EInt(7, ir.TInt64(), sp), Span: sp},
					},
					Type: ir.TInt64(), Span: sp,
				}
			case "select":
				return &ir.Expr{
					Kind: ir.ExprSelect,
					SelectArms: []ir.SelectArm{
						{Name: "a", Source: ir.EVar("ch", chT, sp), BindVar: "v", Body: cancelTkThen("tk", ret), Span: sp},
					},
					Else: ir.EInt(7, ir.TInt64(), sp),
					Type: ir.TInt64(), Span: sp,
				}
			case "short_circuit_and":
				return &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{{
						Kind: ir.StmtLet, Name: "_",
						Value: ir.EBinary(ir.OpAnd, ir.EVar("c", ir.TBool(), sp), cancelTkThen("tk", ret), ir.TBool(), sp),
						Span:  sp,
					}},
					Body: ir.EInt(7, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
				}
			default: // deadline_else
				return &ir.Expr{
					Kind:  ir.ExprDeadline,
					Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 10, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp},
					Body:  cancelTkThen("tk", ret),
					Else:  ir.EInt(7, ir.TInt64(), sp),
					Type:  ir.TInt64(), Span: sp,
				}
			}
		}

		for _, shape := range []string{"expr_if", "stmt_if", "match", "select", "short_circuit_and", "deadline_else"} {
			// Single-branch Result quorum + post-quorum cancel(tk)
			pSingleQ := makeProg(ir.FuncDecl{
				Name:    "single_quorum_mixed_" + shape + "_linear_bad",
				Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "ch", Type: chT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
				Return:  q1ResT,
				Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtLet, Name: "q", Type: q1ResT,
							Value: &ir.Expr{
								Kind:     ir.ExprQuorum,
								Quorum:   1,
								Branches: []ir.ConcurrentBranch{{Name: "only", Expr: makeMixedLinear(shape, retOk(q1ResT, 1)), Span: sp}},
								Type:     q1ResT, Span: sp,
							},
							Span: sp,
						},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					},
					Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
				},
			})
			if res, diags := ir.Verify(pSingleQ); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for single-branch quorum mixed %s linear, got valid=%v diags=%v", shape, res.Valid, diags)
			}

			// Multi-branch race + post-race cancel(tk)
			pMultiRace := makeProg(ir.FuncDecl{
				Name:    "multi_race_mixed_" + shape + "_linear_bad",
				Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "ch", Type: chT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
				Return:  ir.TInt64(),
				Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtLet, Name: "r", Type: ir.TInt64(),
							Value: &ir.Expr{
								Kind: ir.ExprRace,
								Branches: []ir.ConcurrentBranch{
									{Name: "a", Expr: makeMixedLinear(shape, retInt(1)), Span: sp},
									{Name: "b", Expr: ir.EInt(2, ir.TInt64(), sp), Span: sp},
								},
								Type: ir.TInt64(), Span: sp,
							},
							Span: sp,
						},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					},
					Body: ir.EVar("r", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
				},
			})
			if res, diags := ir.Verify(pMultiRace); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for multi-branch race mixed %s linear, got valid=%v diags=%v", shape, res.Valid, diags)
			}

			// Multi-branch quorum + post-quorum cancel(tk)
			pMultiQ := makeProg(ir.FuncDecl{
				Name:    "multi_quorum_mixed_" + shape + "_linear_bad",
				Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "ch", Type: chT, Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
				Return:  q2ResT,
				Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{
							Kind: ir.StmtLet, Name: "q", Type: q2ResT,
							Value: &ir.Expr{
								Kind:   ir.ExprQuorum,
								Quorum: 1,
								Branches: []ir.ConcurrentBranch{
									{Name: "a", Expr: makeMixedLinear(shape, retOk(q2ResT, 1)), Span: sp},
									{Name: "b", Expr: ir.EInt(2, ir.TInt64(), sp), Span: sp},
								},
								Type: q2ResT, Span: sp,
							},
							Span: sp,
						},
						{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
					},
					Body: ir.EVar("q", q2ResT, sp), Type: q2ResT, Span: sp,
				},
			})
			if res, diags := ir.Verify(pMultiQ); res.Valid || !diags.HasCode(ir.ErrUse) {
				t.Fatalf("expected F5-USE for multi-branch quorum mixed %s linear, got valid=%v diags=%v", shape, res.Valid, diags)
			}
		}

		// Hole #2 (UseAffine): mixed diverging/non-diverging inside single-branch Result quorum & multi-branch race -> post-reuse rejected.
		mixedAfIf := &ir.Expr{Kind: ir.ExprIf, Cond: ir.EVar("c", ir.TBool(), sp), Then: spendAfThen(retOk(q1ResT, 1)), Else: ir.EInt(7, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}
		pMixedAfSingleQ := makeProg(ir.FuncDecl{
			Name:    "single_quorum_mixed_if_affine_post_use_bad",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "af", Type: afT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: q1ResT,
						Value: &ir.Expr{
							Kind:     ir.ExprQuorum,
							Quorum:   1,
							Branches: []ir.ConcurrentBranch{{Name: "only", Expr: mixedAfIf, Span: sp}},
							Type:     q1ResT, Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
				},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pMixedAfSingleQ); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for single-branch quorum mixed if affine post-use, got valid=%v diags=%v", res.Valid, diags)
		}

		// Hole #2 (nested single-branch race INSIDE single-branch Result quorum inherits outer concurrent scope).
		pNestedSingleRaceInQuorum := makeProg(ir.FuncDecl{
			Name:    "quorum_containing_single_race_mixed_affine_bad",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "af", Type: afT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "q", Type: q1ResT,
						Value: &ir.Expr{
							Kind:   ir.ExprQuorum,
							Quorum: 1,
							Branches: []ir.ConcurrentBranch{{
								Name: "q_only",
								Expr: &ir.Expr{
									Kind:     ir.ExprRace,
									Branches: []ir.ConcurrentBranch{{Name: "r_only", Expr: mixedAfIf, Span: sp}},
									Type:     ir.TInt64(), Span: sp,
								},
								Span: sp,
							}},
							Type: q1ResT, Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
				},
				Body: ir.EVar("q", q1ResT, sp), Type: q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pNestedSingleRaceInQuorum); res.Valid || !diags.HasCode(ir.ErrUse) {
			t.Fatalf("expected F5-USE for single-branch race nested inside quorum mixed affine, got valid=%v diags=%v", res.Valid, diags)
		}

		// Hole #2 (Positive): standalone single-branch race mixed diverging/non-diverging + post-race cancel(tk) stays VALID (matches eval).
		pSingleRaceMixedOK := makeProg(ir.FuncDecl{
			Name:    "single_race_mixed_if_linear_ok",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  ir.TInt64(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "r", Type: ir.TInt64(),
						Value: &ir.Expr{
							Kind:     ir.ExprRace,
							Branches: []ir.ConcurrentBranch{{Name: "only", Expr: makeMixedLinear("expr_if", retInt(10)), Span: sp}},
							Type:     ir.TInt64(), Span: sp,
						},
						Span: sp,
					},
					{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				},
				Body: ir.EVar("r", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pSingleRaceMixedOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid standalone single-branch race mixed if linear, got valid=%v diags=%v", res.Valid, diags)
		}

		// Hole #2 (Positive): branch-local UseLinear mixed diverging/non-diverging inside multi-branch race & quorum stays VALID.
		localMixedBody := &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtLet, Name: "loc", Type: tkT, Value: reqTicket(), Span: sp},
				{
					Kind: ir.StmtIf, Cond: ir.EVar("c", ir.TBool(), sp),
					Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: cancelVar("loc"), Span: sp}, {Kind: ir.StmtReturn, Value: ir.EInt(10, ir.TInt64(), sp), Span: sp}},
					Span: sp,
				},
				{Kind: ir.StmtExpr, Expr: cancelVar("loc"), Span: sp},
			},
			Body: ir.EInt(20, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
		}
		pLocalMixedRaceOK := makeProg(ir.FuncDecl{
			Name:    "multi_race_branch_local_mixed_if_linear_ok",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}},
			Return:  ir.TInt64(),
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind: ir.ExprRace,
				Branches: []ir.ConcurrentBranch{
					{Name: "a", Expr: localMixedBody, Span: sp},
					{Name: "b", Expr: ir.EInt(30, ir.TInt64(), sp), Span: sp},
				},
				Type: ir.TInt64(), Span: sp,
			},
		})
		if res, diags := ir.Verify(pLocalMixedRaceOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid multi-branch race branch-local mixed if linear, got valid=%v diags=%v", res.Valid, diags)
		}

		// Hole #2 (Positive): single-branch Result quorum where BOTH diverging and live arms consume outer UseLinear stays VALID.
		bothConsumeIf := &ir.Expr{
			Kind: ir.ExprIf,
			Cond: ir.EVar("c", ir.TBool(), sp),
			Then: cancelTkThen("tk", retOk(q1ResT, 1)),
			Else: cancelTkThen("tk", ir.EInt(2, ir.TInt64(), sp)),
			Type: ir.TInt64(), Span: sp,
		}
		pSingleQBothOK := makeProg(ir.FuncDecl{
			Name:    "single_quorum_both_arms_consume_linear_ok",
			Params:  []ir.ParamDecl{{Name: "c", Type: ir.TBool(), Span: sp}, {Name: "tk", Type: tkT, Span: sp}},
			Return:  q1ResT,
			Effects: effs, Span: sp,
			Body: &ir.Expr{
				Kind:     ir.ExprQuorum,
				Quorum:   1,
				Branches: []ir.ConcurrentBranch{{Name: "only", Expr: bothConsumeIf, Span: sp}},
				Type:     q1ResT, Span: sp,
			},
		})
		if res, diags := ir.Verify(pSingleQBothOK); !res.Valid || diags.HasErrors() {
			t.Fatalf("expected valid single-branch quorum when both diverging and live arms consume outer tk, got valid=%v diags=%v", res.Valid, diags)
		}

		// Hole #3: Unconsumed mut UseLinear & UseAffine false->true->false roundtrip inside multi-branch race/quorum MUST reject.
		roundtripTk := &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtExpr, Expr: cancelVar("tk"), Span: sp},
				{Kind: ir.StmtAssign, Name: "tk", Value: reqTicket(), Span: sp},
			},
			Body: unitExpr(), Type: ir.TUnit(), Span: sp,
		}
		roundtripAf := &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp},
				{Kind: ir.StmtAssign, Name: "af", Value: ir.EVar("a2", afT, sp), Span: sp},
			},
			Body: unitExpr(), Type: ir.TUnit(), Span: sp,
		}
		qUnitT := ir.TSeq(ir.TUnit(), 1, 2)
		for _, kind := range []ir.ExprKind{ir.ExprRace, ir.ExprQuorum} {
			for _, rev := range []bool{false, true} {
				branchesTk := []ir.ConcurrentBranch{{Name: "a", Expr: roundtripTk, Span: sp}, {Name: "b", Expr: unitExpr(), Span: sp}}
				branchesAf := []ir.ConcurrentBranch{{Name: "a", Expr: roundtripAf, Span: sp}, {Name: "b", Expr: unitExpr(), Span: sp}}
				if rev {
					branchesTk = []ir.ConcurrentBranch{{Name: "b", Expr: unitExpr(), Span: sp}, {Name: "a", Expr: roundtripTk, Span: sp}}
					branchesAf = []ir.ConcurrentBranch{{Name: "b", Expr: unitExpr(), Span: sp}, {Name: "a", Expr: roundtripAf, Span: sp}}
				}
				concTk := &ir.Expr{Kind: kind, Branches: branchesTk, Type: ir.TUnit(), Span: sp}
				concAf := &ir.Expr{Kind: kind, Branches: branchesAf, Type: ir.TUnit(), Span: sp}
				if kind == ir.ExprQuorum {
					concTk.Quorum, concTk.Type = 1, qUnitT
					concAf.Quorum, concAf.Type = 1, qUnitT
				}
				pTkRT := makeProg(ir.FuncDecl{
					Name: "multi_roundtrip_tk_bad", Return: ir.TUnit(), Effects: effs, Span: sp,
					Body: &ir.Expr{
						Kind: ir.ExprBlock,
						Stmts: []*ir.Stmt{
							{Kind: ir.StmtLet, Name: "tk", Mutable: true, Type: tkT, Value: reqTicket(), Span: sp},
							{Kind: ir.StmtLet, Name: "_", Value: concTk, Span: sp},
						},
						Body: cancelVar("tk"), Type: ir.TUnit(), Span: sp,
					},
				})
				if res, diags := ir.Verify(pTkRT); res.Valid || !diags.HasCode(ir.ErrUse) {
					t.Fatalf("expected F5-USE for multi-branch %s (rev=%v) unconsumed mut linear roundtrip, got valid=%v diags=%v", kind, rev, res.Valid, diags)
				}

				pAfRT := makeProg(ir.FuncDecl{
					Name: "multi_roundtrip_af_bad", Params: []ir.ParamDecl{{Name: "a1", Type: afT, Span: sp}, {Name: "a2", Type: afT, Span: sp}},
					Return: ir.TUnit(), Effects: effs, Span: sp,
					Body: &ir.Expr{
						Kind: ir.ExprBlock,
						Stmts: []*ir.Stmt{
							{Kind: ir.StmtLet, Name: "af", Mutable: true, Type: afT, Value: ir.EVar("a1", afT, sp), Span: sp},
							{Kind: ir.StmtLet, Name: "_", Value: concAf, Span: sp},
						},
						Body: &ir.Expr{Kind: ir.ExprBlock, Stmts: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: callSpendAf("af"), Span: sp}}, Body: unitExpr(), Type: ir.TUnit(), Span: sp},
						Type: ir.TUnit(), Span: sp,
					},
				})
				if res, diags := ir.Verify(pAfRT); res.Valid || !diags.HasCode(ir.ErrUse) {
					t.Fatalf("expected F5-USE for multi-branch %s (rev=%v) unconsumed mut affine roundtrip, got valid=%v diags=%v", kind, rev, res.Valid, diags)
				}
			}

			// Positive: single-branch roundtrip AND branch-local mut roundtrip inside multi-branch stay VALID.
			singleRT := &ir.Expr{Kind: kind, Branches: []ir.ConcurrentBranch{{Name: "only", Expr: roundtripTk, Span: sp}}, Type: ir.TUnit(), Span: sp}
			if kind == ir.ExprQuorum {
				singleRT.Quorum, singleRT.Type = 1, ir.TSeq(ir.TUnit(), 1, 1)
			}
			pSingleRTOK := makeProg(ir.FuncDecl{
				Name: "single_roundtrip_tk_ok", Return: ir.TUnit(), Effects: effs, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "tk", Mutable: true, Type: tkT, Value: reqTicket(), Span: sp},
						{Kind: ir.StmtLet, Name: "_", Value: singleRT, Span: sp},
					},
					Body: cancelVar("tk"), Type: ir.TUnit(), Span: sp,
				},
			})
			if res, diags := ir.Verify(pSingleRTOK); !res.Valid || diags.HasErrors() {
				t.Fatalf("expected valid single-branch %s mut linear roundtrip, got valid=%v diags=%v", kind, res.Valid, diags)
			}

			localRT := &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "loc", Mutable: true, Type: tkT, Value: reqTicket(), Span: sp},
					{Kind: ir.StmtExpr, Expr: cancelVar("loc"), Span: sp},
					{Kind: ir.StmtAssign, Name: "loc", Value: reqTicket(), Span: sp},
					{Kind: ir.StmtExpr, Expr: cancelVar("loc"), Span: sp},
				},
				Body: unitExpr(), Type: ir.TUnit(), Span: sp,
			}
			multiLocalRT := &ir.Expr{
				Kind:     kind,
				Branches: []ir.ConcurrentBranch{{Name: "a", Expr: localRT, Span: sp}, {Name: "b", Expr: unitExpr(), Span: sp}},
				Type:     ir.TUnit(), Span: sp,
			}
			if kind == ir.ExprQuorum {
				multiLocalRT.Quorum, multiLocalRT.Type = 1, qUnitT
			}
			pMultiLocalRTOK := makeProg(ir.FuncDecl{
				Name: "multi_local_roundtrip_tk_ok", Return: multiLocalRT.Type, Effects: effs, Span: sp,
				Body: multiLocalRT,
			})
			if res, diags := ir.Verify(pMultiLocalRTOK); !res.Valid || diags.HasErrors() {
				t.Fatalf("expected valid multi-branch %s branch-local mut linear roundtrip, got valid=%v diags=%v", kind, res.Valid, diags)
			}
		}
	})
}
