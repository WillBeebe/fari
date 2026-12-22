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
