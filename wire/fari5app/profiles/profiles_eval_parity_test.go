package profiles

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildEvalParityProgram(t *testing.T) *ir.Program {
	t.Helper()
	src := ir.NewSourceFile("eval_parity.fari", []byte("fari 5\nexport application eval_parity\n"))
	sp := src.SpanOf(0, len(src.Bytes))

	prog := ir.NewProgram("eval_parity")
	prog.Source = src
	prog.Profile.AllowFloat64 = true

	fixed2 := ir.TFixed(2, 18, ir.RoundHalfEven)
	optU64 := ir.TOption(ir.TUInt64())
	seqU64 := ir.TSeq(ir.TUInt64(), 0, 8)
	f64Reject := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNReject, Inf: ir.InfReject, Rounding: ir.RoundHalfEven})

	prog.Types = []ir.TypeDecl{
		{
			Name: "ItemRecord",
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "item_id", Type: ir.TUtf8(1, 64), Span: sp},
				ir.FieldDecl{Name: "version", Type: ir.TUInt64(), Span: sp},
				ir.FieldDecl{Name: "tag", Type: ir.TOption(ir.TUtf8(1, 32)), OmitIfMissing: true, Span: sp},
				ir.FieldDecl{Name: "label", Type: ir.TUtf8(1, 64), Span: sp},
			),
			Span: sp,
		},
		{
			Name: "ScoreRequest",
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "threshold", Type: f64Reject, Span: sp},
			),
			Span: sp,
		},
		{
			Name: "ScoreResponse",
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "doubled", Type: f64Reject, Span: sp},
			),
			Span: sp,
		},
		{
			Name: "ParityError",
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "code", Type: ir.TUtf8(1, 64), Span: sp},
			),
			Span: sp,
		},
	}

	eBin := func(op ir.BinOp, l, r *ir.Expr, typ *ir.Type, pol ir.OverflowPolicy, rm ir.RoundingMode) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprBinary, BinOp: op, Left: l, Right: r, Type: typ, Overflow: pol, Rounding: rm, Span: sp}
	}

	prog.Functions = []ir.FuncDecl{
		{
			Name:    "mul_u64_checked",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TUInt64(), Span: sp}, {Name: "b", Type: ir.TUInt64(), Span: sp}},
			Return:  ir.TUInt64(),
			Body:    eBin(ir.OpMul, ir.EVar("a", ir.TUInt64(), sp), ir.EVar("b", ir.TUInt64(), sp), ir.TUInt64(), ir.OverflowChecked, ""),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "mul_u64_sat",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TUInt64(), Span: sp}, {Name: "b", Type: ir.TUInt64(), Span: sp}},
			Return:  ir.TUInt64(),
			Body:    eBin(ir.OpMul, ir.EVar("a", ir.TUInt64(), sp), ir.EVar("b", ir.TUInt64(), sp), ir.TUInt64(), ir.OverflowSaturating, ""),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "div_i64_exact",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}, {Name: "b", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body:    eBin(ir.OpDiv, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), ir.OverflowExact, ""),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "neg_i8_checked",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt8(), Span: sp}},
			Return:  ir.TInt8(),
			Body:    &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNeg, Value: ir.EVar("a", ir.TInt8(), sp), Type: ir.TInt8(), Overflow: ir.OverflowChecked, Span: sp},
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "shl_u32_checked",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TUInt32(), Span: sp}, {Name: "sh", Type: ir.TUInt32(), Span: sp}},
			Return:  ir.TUInt32(),
			Body:    eBin(ir.OpShl, ir.EVar("a", ir.TUInt32(), sp), ir.EVar("sh", ir.TUInt32(), sp), ir.TUInt32(), ir.OverflowChecked, ""),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "mul_fixed2",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: fixed2, Span: sp}, {Name: "b", Type: fixed2, Span: sp}},
			Return:  fixed2,
			Body:    eBin(ir.OpMul, ir.EVar("a", fixed2, sp), ir.EVar("b", fixed2, sp), fixed2, ir.OverflowChecked, ir.RoundHalfEven),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "div_fixed2",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: fixed2, Span: sp}, {Name: "b", Type: fixed2, Span: sp}},
			Return:  fixed2,
			Body:    eBin(ir.OpDiv, ir.EVar("a", fixed2, sp), ir.EVar("b", fixed2, sp), fixed2, ir.OverflowChecked, ir.RoundHalfEven),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "cast_i64_to_i8",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt8(),
			Body:    &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("a", ir.TInt64(), sp), Type: ir.TInt8(), Overflow: ir.OverflowChecked, Span: sp},
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "cast_i64_to_u64",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TUInt64(),
			Body:    &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("a", ir.TInt64(), sp), Type: ir.TUInt64(), Overflow: ir.OverflowChecked, Span: sp},
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "cast_i64_to_fixed2",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}},
			Return:  fixed2,
			Body:    &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("a", ir.TInt64(), sp), Type: fixed2, Overflow: ir.OverflowChecked, Rounding: ir.RoundHalfEven, Span: sp},
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "cast_fixed2_to_i64",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: fixed2, Span: sp}},
			Return:  ir.TInt64(),
			Body:    &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("a", fixed2, sp), Type: ir.TInt64(), Overflow: ir.OverflowChecked, Rounding: ir.RoundHalfEven, Span: sp},
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:   "nested_block_return",
			Export: true,
			Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: sp}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Type: ir.TInt64(),
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{
							Kind: ir.ExprBlock,
							Type: ir.TUnit(),
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtIf,
									Cond: ir.EVar("flag", ir.TBool(), sp),
									Then: []*ir.Stmt{
										{Kind: ir.StmtReturn, Value: ir.EInt(42, ir.TInt64(), sp), Span: sp},
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp},
							Span: sp,
						},
						Span: sp,
					},
				},
				Body: ir.EInt(999, ir.TInt64(), sp),
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
		{
			Name:    "eq_opt_u64",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: optU64, Span: sp}, {Name: "b", Type: optU64, Span: sp}},
			Return:  ir.TBool(),
			Body:    eBin(ir.OpEq, ir.EVar("a", optU64, sp), ir.EVar("b", optU64, sp), ir.TBool(), "", ""),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:    "ne_opt_u64",
			Export:  true,
			Params:  []ir.ParamDecl{{Name: "a", Type: optU64, Span: sp}, {Name: "b", Type: optU64, Span: sp}},
			Return:  ir.TBool(),
			Body:    eBin(ir.OpNe, ir.EVar("a", optU64, sp), ir.EVar("b", optU64, sp), ir.TBool(), "", ""),
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:   "get_seq_item",
			Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: seqU64, Span: sp}, {Name: "idx", Type: ir.TUInt64(), Span: sp}},
			Return: optU64,
			Body: &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollSeqGet,
				Target: ir.EVar("xs", seqU64, sp),
				Args:   []*ir.Expr{ir.EVar("idx", ir.TUInt64(), sp)},
				Type:   optU64,
				Span:   sp,
			},
			MaxWork: 8,
			Span:    sp,
		},
		{
			// Unreferenced function using seq_get must still emit valid compilable Go.
			Name:   "unreferenced_seq_get",
			Export: false,
			Params: []ir.ParamDecl{{Name: "xs", Type: seqU64, Span: sp}},
			Return: optU64,
			Body: &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollSeqGet,
				Target: ir.EVar("xs", seqU64, sp),
				Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp)},
				Type:   optU64,
				Span:   sp,
			},
			MaxWork: 8,
			Span:    sp,
		},
		{
			Name:   "handle_score",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("ScoreRequest"), Span: sp}},
			Return: ir.TNamed("ScoreResponse"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "ScoreResponse",
				Type:     ir.TNamed("ScoreResponse"),
				Fields: []ir.FieldInit{
					{
						Name: "doubled",
						Value: eBin(
							ir.OpMul,
							&ir.Expr{Kind: ir.ExprField, Target: ir.EVar("req", ir.TNamed("ScoreRequest"), sp), Field: "threshold", Type: f64Reject, Span: sp},
							&ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 2.0, Type: f64Reject, Span: sp},
							f64Reject,
							ir.OverflowChecked,
							ir.RoundHalfEven,
						),
					},
				},
				Span: sp,
			},
			MaxWork: 16,
			Span:    sp,
		},
	}

	prog.Stores = []ir.StoreSpec{
		{
			Name:    "item_store",
			Kind:    ir.StoreKV,
			Version: "v1",
			Entities: []ir.EntitySpec{
				{
					Name:       "items",
					KeyType:    ir.TUtf8(1, 64),
					ValueType:  ir.TNamed("ItemRecord"),
					Indexes:    []string{"tag"},
					MaxRecords: 64,
					Span:       sp,
				},
			},
			Transactions: []ir.TxPlanSpec{
				{Name: "tx_items", Reads: []string{"items"}, Writes: []string{"items"}, ConflictKey: "version", MaxOps: 4, Span: sp},
			},
			Span: sp,
		},
	}
	prog.Services = []ir.ServiceSpec{
		{
			Name:     "parity_service",
			Version:  "1.0.0",
			StoreRef: "item_store",
			Routes: []ir.RouteSpec{
				{
					Name:       "score",
					Method:     "GET",
					Path:       "/v1/score",
					InputType:  ir.TNamed("ScoreRequest"),
					OutputType: ir.TNamed("ScoreResponse"),
					ErrorType:  ir.TNamed("ParityError"),
					HandlerFn:  "handle_score",
					Span:       sp,
				},
			},
			Span: sp,
		},
	}
	prog.Clients = []ir.ClientSpec{
		{
			Name:          "parity_client",
			TargetService: "parity_service",
			Endpoints: []ir.ClientEndpointSpec{
				{
					Name:       "score",
					RouteRef:   "score",
					InputType:  ir.TNamed("ScoreRequest"),
					OutputType: ir.TNamed("ScoreResponse"),
					Retry:      ir.RetryPolicy{MaxAttempts: 1, Backoff: ir.BackoffFixed, IdempotentOnly: true},
					Span:       sp,
				},
			},
			Span: sp,
		},
	}

	if res, diags := ir.Verify(prog); diags.HasErrors() || !res.Valid {
		t.Fatalf("eval parity program ir.Verify failed: %v", diags)
	}
	if rep, diags := caps.Admit(prog, caps.TargetGoApp); diags.HasErrors() || !rep.Admitted {
		t.Fatalf("eval parity program caps.Admit failed: %v", diags)
	}
	return prog
}

func TestCompiledFunctionsMatchEvalSemantics(t *testing.T) {
	prog := buildEvalParityProgram(t)

	// Step 1: Independently verify ground-truth behavior directly in fari5app/eval.
	mustEvalErr := func(fn string, args ...eval.Value) {
		t.Helper()
		if res, err := eval.EvalFunc(prog, fn, args, nil); err == nil {
			t.Fatalf("expected eval error for %s(%v), got %+v", fn, args, res.Value)
		}
	}
	mustEvalVal := func(fn string, args ...eval.Value) eval.Value {
		t.Helper()
		res, err := eval.EvalFunc(prog, fn, args, nil)
		if err != nil {
			t.Fatalf("eval %s(%v) failed: %v", fn, args, err)
		}
		return res.Value
	}

	mustEvalErr("mul_u64_checked", eval.UInt64Val(2), eval.UInt64Val(9223372036854775808))
	if v := mustEvalVal("mul_u64_sat", eval.UInt64Val(2), eval.UInt64Val(9223372036854775808)); v.UintVal != ^uint64(0) {
		t.Fatalf("eval mul_u64_sat = %d", v.UintVal)
	}
	mustEvalErr("div_i64_exact", eval.Int64Val(5), eval.Int64Val(2))
	if v := mustEvalVal("div_i64_exact", eval.Int64Val(6), eval.Int64Val(2)); v.IntVal != 3 {
		t.Fatalf("eval div_i64_exact(6,2) = %d", v.IntVal)
	}
	mustEvalErr("neg_i8_checked", eval.Int8Val(-128))
	mustEvalErr("shl_u32_checked", eval.UInt32Val(1), eval.UInt32Val(32))
	if v := mustEvalVal("mul_fixed2", eval.FixedVal(150, 2, 18, ir.RoundHalfEven), eval.FixedVal(200, 2, 18, ir.RoundHalfEven)); v.IntVal != 300 {
		t.Fatalf("eval mul_fixed2(1.50, 2.00) = %d, want 300", v.IntVal)
	}
	if v := mustEvalVal("mul_fixed2", eval.FixedVal(125, 2, 18, ir.RoundHalfEven), eval.FixedVal(10, 2, 18, ir.RoundHalfEven)); v.IntVal != 12 {
		t.Fatalf("eval mul_fixed2(1.25, 0.10) = %d, want 12", v.IntVal)
	}
	if v := mustEvalVal("div_fixed2", eval.FixedVal(300, 2, 18, ir.RoundHalfEven), eval.FixedVal(200, 2, 18, ir.RoundHalfEven)); v.IntVal != 150 {
		t.Fatalf("eval div_fixed2(3.00, 2.00) = %d, want 150", v.IntVal)
	}
	mustEvalErr("cast_i64_to_i8", eval.Int64Val(300))
	mustEvalErr("cast_i64_to_u64", eval.Int64Val(-1))
	if v := mustEvalVal("cast_i64_to_fixed2", eval.Int64Val(5)); v.IntVal != 500 {
		t.Fatalf("eval cast_i64_to_fixed2(5) = %d, want 500", v.IntVal)
	}
	if v := mustEvalVal("cast_fixed2_to_i64", eval.FixedVal(250, 2, 18, ir.RoundHalfEven)); v.IntVal != 2 {
		t.Fatalf("eval cast_fixed2_to_i64(2.50) = %d, want 2", v.IntVal)
	}
	if v := mustEvalVal("cast_fixed2_to_i64", eval.FixedVal(350, 2, 18, ir.RoundHalfEven)); v.IntVal != 4 {
		t.Fatalf("eval cast_fixed2_to_i64(3.50) = %d, want 4", v.IntVal)
	}
	if v := mustEvalVal("nested_block_return", eval.BoolVal(true)); v.IntVal != 42 {
		t.Fatalf("eval nested_block_return(true) = %d, want 42", v.IntVal)
	}
	if v := mustEvalVal("nested_block_return", eval.BoolVal(false)); v.IntVal != 999 {
		t.Fatalf("eval nested_block_return(false) = %d, want 999", v.IntVal)
	}
	if v := mustEvalVal("eq_opt_u64", eval.OptionSome(eval.UInt64Val(7)), eval.OptionSome(eval.UInt64Val(7))); !v.BoolVal {
		t.Fatalf("eval eq_opt_u64(Some(7), Some(7)) = false")
	}
	if v := mustEvalVal("get_seq_item", eval.SeqVal(8, eval.UInt64Val(11), eval.UInt64Val(22)), eval.UInt64Val(1)); !v.IsSome || v.Inner.UintVal != 22 {
		t.Fatalf("eval get_seq_item([11,22], 1) = %+v", v)
	}
	if v := mustEvalVal("get_seq_item", eval.SeqVal(8, eval.UInt64Val(11)), eval.UInt64Val(5)); v.IsSome {
		t.Fatalf("eval get_seq_item([11], 5) = %+v, want None", v)
	}

	// Step 2: Generate standalone P4 module and prove compiled Go matches eval on every single case!
	bundle, diags := Generate(prog, Options{
		PackageName: "evalparity",
		Profiles:    []ProfileKind{ProfileStore, ProfileService, ProfileClient},
	})
	if diags.HasErrors() {
		t.Fatalf("Generate(eval_parity) failed:\n%s", diags.Error())
	}

	modDir := t.TempDir()
	writeStandaloneGoMod(t, modDir, "example.com/evalparity")
	if err := bundle.WriteToDir(modDir); err != nil {
		t.Fatalf("WriteToDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "parity_driver_test.go"), []byte(generatedEvalParityDriver), 0o644); err != nil {
		t.Fatalf("write parity_driver_test.go: %v", err)
	}

	if vetOut, err := runOfflineGo(modDir, "vet", "./..."); err != nil {
		t.Fatalf("eval_parity go vet failed: %v\n%s", err, vetOut)
	}
	testOut, err := runOfflineGo(modDir, "test", "-v", "-race", "-count=1", "./...")
	if err != nil {
		t.Fatalf("eval_parity go test -race failed: %v\n%s", err, testOut)
	}
	t.Logf("Eval parity standalone output:\n%s", testOut)
}

func TestUnsupportedConstructRejectedAtSpan(t *testing.T) {
	src := ir.NewSourceFile("bad_fn.fari", []byte("fari 5\nexport application bad_fn\n// bad expr span marker\n"))
	sp := src.SpanOf(0, len(src.Bytes))
	badSpan := src.SpanOf(33, 55) // non-zero span pointing inside source

	prog := ir.NewProgram("bad_fn")
	prog.Source = src
	prog.Types = []ir.TypeDecl{
		{Name: "Req", Body: ir.TRecord("", ir.FieldDecl{Name: "x", Type: ir.TSeq(ir.TUInt64(), 0, 4), Span: sp}), Span: sp},
		{Name: "Resp", Body: ir.TRecord("", ir.FieldDecl{Name: "y", Type: ir.TUInt64(), Span: sp}), Span: sp},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "handle_bad",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("Req"), Span: sp}},
			Return: ir.TNamed("Resp"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "Resp",
				Type:     ir.TNamed("Resp"),
				Fields: []ir.FieldInit{
					{
						Name: "y",
						Value: &ir.Expr{
							Kind:     ir.ExprFold,
							Target:   &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("req", ir.TNamed("Req"), sp), Field: "x", Type: ir.TSeq(ir.TUInt64(), 0, 4), Span: sp},
							Init:     ir.EUInt(0, ir.TUInt64(), sp),
							AccVar:   "acc",
							ElemVar:  "el",
							MaxSteps: 8,
							Body:     ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt64(), sp), ir.EVar("el", ir.TUInt64(), sp), ir.TUInt64(), sp),
							Type:     ir.TUInt64(),
							Span:     badSpan,
						},
					},
				},
				Span: sp,
			},
			MaxWork: 32,
			Span:    sp,
		},
	}
	prog.Services = []ir.ServiceSpec{
		{
			Name:    "bad_svc",
			Version: "1.0.0",
			Routes: []ir.RouteSpec{
				{Name: "run", Method: "POST", Path: "/v1/run", InputType: ir.TNamed("Req"), OutputType: ir.TNamed("Resp"), HandlerFn: "handle_bad", Span: sp},
			},
			Span: sp,
		},
	}

	_, diags := Generate(prog, Options{PackageName: "badfn", Profiles: []ProfileKind{ProfileService}})
	if !diags.HasErrors() {
		t.Fatalf("expected error diagnostic for unsupported ExprFold in P4-referenced handler")
	}
	foundSpan := false
	for _, d := range diags {
		if d.Span.Start == badSpan.Start && d.Span.End == badSpan.End && strings.Contains(d.Message, "fold") {
			foundSpan = true
			break
		}
	}
	if !foundSpan {
		t.Fatalf("expected diagnostic anchored at offending span %+v, got: %v", badSpan, diags)
	}
}

const generatedEvalParityDriver = `package evalparity

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
)

type parityMemBackend struct {
	mu   sync.Mutex
	snap *StoreSnapshot
}

func (b *parityMemBackend) LoadSnapshot(_ context.Context) (*StoreSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.snap == nil {
		return nil, nil
	}
	return cloneStoreSnapshot(b.snap)
}

func (b *parityMemBackend) CommitAtomic(_ context.Context, expectedRev uint64, next *StoreSnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := uint64(0)
	if b.snap != nil {
		cur = b.snap.Revision
	}
	if cur != expectedRev {
		return NewAppError(ErrCodeConflict, 409, false, "cas")
	}
	cp, err := cloneStoreSnapshot(next)
	if err != nil {
		return err
	}
	b.snap = cp
	return nil
}

func TestCompiledParityWithEval(t *testing.T) {
	// 1. Overflow policy: checked fails, saturating clamps, exact rejects remainder, neg MinInt8 fails, shift >= width fails.
	if v, err := FnMulU64CheckedChecked(2, 9223372036854775808); err == nil {
		t.Fatalf("expected overflow error for 2 * 9223372036854775808, got %d", v)
	}
	if v, err := FnMulU64SatChecked(2, 9223372036854775808); err != nil || v != ^uint64(0) {
		t.Fatalf("mul_u64_sat = (%d, %v), want MaxUint64", v, err)
	}
	if v, err := FnDivI64ExactChecked(5, 2); err == nil {
		t.Fatalf("expected exact-div error for 5/2, got %d", v)
	}
	if v, err := FnDivI64ExactChecked(6, 2); err != nil || v != 3 {
		t.Fatalf("div_i64_exact(6,2) = (%d, %v), want 3", v, err)
	}
	if v, err := FnNegI8CheckedChecked(-128); err == nil {
		t.Fatalf("expected overflow on -int8(-128), got %d", v)
	}
	if v, err := FnShlU32CheckedChecked(1, 32); err == nil {
		t.Fatalf("expected shift out-of-range for sh=32, got %d", v)
	}

	// 2. Fixed<2> rescaling and half_even rounding.
	if v, err := FnMulFixed2Checked(150, 200); err != nil || v != 300 {
		t.Fatalf("mul_fixed2(1.50, 2.00) = (%d, %v), want 300 (3.00)", v, err)
	}
	if v, err := FnMulFixed2Checked(125, 10); err != nil || v != 12 {
		t.Fatalf("mul_fixed2(1.25, 0.10) = (%d, %v), want 12 (half_even)", v, err)
	}
	if v, err := FnDivFixed2Checked(300, 200); err != nil || v != 150 {
		t.Fatalf("div_fixed2(3.00, 2.00) = (%d, %v), want 150 (1.50)", v, err)
	}

	// 3. Checked casts (narrowing overflow, negative-to-unsigned, Int->Fixed scaling, Fixed->Int half_even).
	if v, err := FnCastI64ToI8Checked(300); err == nil {
		t.Fatalf("expected overflow on Int64(300) as Int8, got %d", v)
	}
	if v, err := FnCastI64ToI8Checked(100); err != nil || v != 100 {
		t.Fatalf("cast_i64_to_i8(100) = (%d, %v), want 100", v, err)
	}
	if v, err := FnCastI64ToU64Checked(-1); err == nil {
		t.Fatalf("expected underflow on Int64(-1) as UInt64, got %d", v)
	}
	if v, err := FnCastI64ToFixed2Checked(5); err != nil || v != 500 {
		t.Fatalf("cast_i64_to_fixed2(5) = (%d, %v), want 500", v, err)
	}
	if v, err := FnCastFixed2ToI64Checked(250); err != nil || v != 2 {
		t.Fatalf("cast_fixed2_to_i64(2.50) = (%d, %v), want 2", v, err)
	}
	if v, err := FnCastFixed2ToI64Checked(350); err != nil || v != 4 {
		t.Fatalf("cast_fixed2_to_i64(3.50) = (%d, %v), want 4", v, err)
	}

	// 4. Nested ExprBlock early StmtReturn exits enclosing function.
	if v, err := FnNestedBlockReturnChecked(true); err != nil || v != 42 {
		t.Fatalf("nested_block_return(true) = (%d, %v), want 42", v, err)
	}
	if v, err := FnNestedBlockReturnChecked(false); err != nil || v != 999 {
		t.Fatalf("nested_block_return(false) = (%d, %v), want 999", v, err)
	}

	// 5. Option value equality with distinct Go pointers.
	a7, b7, c8 := uint64(7), uint64(7), uint64(8)
	if eq, err := FnEqOptU64Checked(&a7, &b7); err != nil || !eq {
		t.Fatalf("eq_opt_u64(Some(7), Some(7)) = (%v, %v), want true", eq, err)
	}
	if ne, err := FnNeOptU64Checked(&a7, &b7); err != nil || ne {
		t.Fatalf("ne_opt_u64(Some(7), Some(7)) = (%v, %v), want false", ne, err)
	}
	if eq, err := FnEqOptU64Checked(&a7, &c8); err != nil || eq {
		t.Fatalf("eq_opt_u64(Some(7), Some(8)) = (%v, %v), want false", eq, err)
	}
	if eq, err := FnEqOptU64Checked(nil, nil); err != nil || !eq {
		t.Fatalf("eq_opt_u64(None, None) = (%v, %v), want true", eq, err)
	}

	// 6. seq_get returns Option<UInt64> (in-bounds & out-of-bounds).
	got1, err := FnGetSeqItemChecked([]uint64{11, 22}, 1)
	if err != nil || got1 == nil || *got1 != 22 {
		t.Fatalf("get_seq_item([11,22], 1) = (%v, %v), want Some(22)", got1, err)
	}
	gotOOB, err := FnGetSeqItemChecked([]uint64{11}, 5)
	if err != nil || gotOOB != nil {
		t.Fatalf("get_seq_item([11], 5) = (%v, %v), want None", gotOOB, err)
	}
}

func TestStoreOptionIndexDeepEqualityAndMonotonicVersionCAS(t *testing.T) {
	ctx := context.Background()
	st, err := NewItemStore(&parityMemBackend{}, NewTraceRecorder())
	if err != nil {
		t.Fatalf("NewItemStore: %v", err)
	}
	vip := "vip"
	rec1 := ItemRecord{ItemID: "i1", Version: 1, Tag: &vip, Label: "initial"}
	rec2 := ItemRecord{ItemID: "i2", Version: 1, Tag: nil, Label: "untagged"}
	if _, _, _, _, err := st.CreateItems(ctx, "i1", rec1, "k1", CanonicalDigest(rec1)); err != nil {
		t.Fatalf("CreateItems i1: %v", err)
	}
	if _, _, _, _, err := st.CreateItems(ctx, "i2", rec2, "k2", CanonicalDigest(rec2)); err != nil {
		t.Fatalf("CreateItems i2: %v", err)
	}

	// FindItemsByTag must match Option by value using a fresh pointer, not pointer address!
	vipFresh := "vip"
	found, _, _, err := st.FindItemsByTag(ctx, &vipFresh)
	if err != nil || len(found) != 1 || found[0].ItemID != "i1" {
		t.Fatalf("FindItemsByTag(Some(vip)) failed: got=%+v err=%v", found, err)
	}
	foundNil, _, _, err := st.FindItemsByTag(ctx, nil)
	if err != nil || len(foundNil) != 1 || foundNil[0].ItemID != "i2" {
		t.Fatalf("FindItemsByTag(None) failed: got=%+v err=%v", foundNil, err)
	}

	// Monotonic CAS: updater does NOT bump integer Version field (leaves Version=1),
	// yet RecordVersions advances to 2 so a subsequent stale expectedVersion=1 MUST fail!
	noBump := func(cur ItemRecord, _ string) (ItemRecord, error) {
		cur.Label = "updated-without-bumping-version"
		return cur, nil
	}
	if _, _, _, _, err := st.UpdateItems(ctx, "i1", 1, noBump, "ku1", CanonicalDigest("ku1")); err != nil {
		t.Fatalf("first UpdateItems(expectedVersion=1) failed: %v", err)
	}
	if _, _, _, _, err := st.UpdateItems(ctx, "i1", 1, noBump, "ku2-stale", CanonicalDigest("ku2-stale")); AppErrorCode(err) != ErrCodeConflict {
		t.Fatalf("expected CONFLICT on stale expectedVersion=1 after non-bumping update, got %v", err)
	}
	if _, _, _, _, err := st.UpdateItems(ctx, "i1", 2, noBump, "ku2-valid", CanonicalDigest("ku2-valid")); err != nil {
		t.Fatalf("UpdateItems(expectedVersion=2) failed: %v", err)
	}
}

func TestFloat64QueryParamRoundTripAndNaNRejection(t *testing.T) {
	ctx := context.Background()
	svc, err := NewParityService(DefaultParityServiceHandlers{}, nil, NewTraceRecorder())
	if err != nil {
		t.Fatalf("NewParityService: %v", err)
	}
	srv := httptest.NewServer(svc.HTTPHandler())
	defer srv.Close()

	cl, err := NewParityClient(NewHTTPClientTransport(srv.URL, srv.Client()), nil, NewTraceRecorder(), nil)
	if err != nil {
		t.Fatalf("NewParityClient: %v", err)
	}
	resp, err := cl.Score(ctx, ScoreRequest{Threshold: 1.25})
	if err != nil || resp.Doubled != 2.5 {
		t.Fatalf("Float64 GET query round-trip failed: resp=%+v err=%v", resp, err)
	}
	// Zero-valued required Float64 query param MUST still be sent by the client and accepted (200).
	respZero, err := cl.Score(ctx, ScoreRequest{Threshold: 0})
	if err != nil || respZero.Doubled != 0 {
		t.Fatalf("Float64 zero GET query round-trip failed: resp=%+v err=%v", respZero, err)
	}
	// Missing required query parameter on GET MUST return HTTP 400 (never silently default to 0!).
	missingResp := svc.Dispatch(ctx, DispatchRequest{
		Method: "GET",
		Path:   "/v1/score",
	})
	if missingResp.Status != 400 || missingResp.Error == nil || missingResp.Error.Code != ErrCodeValidation {
		t.Fatalf("expected 400 VALIDATION_ERROR on GET /v1/score without required threshold, got %+v", missingResp)
	}
	// NaN query param must be rejected with HTTP 400 under NaNReject policy.
	nanResp := svc.Dispatch(ctx, DispatchRequest{
		Method: "GET",
		Path:   "/v1/score",
		Query:  map[string]string{"threshold": "NaN"},
	})
	if nanResp.Status != 400 || nanResp.Error == nil || nanResp.Error.Code != ErrCodeValidation {
		t.Fatalf("expected 400 VALIDATION_ERROR on NaN Float64 query param, got %+v", nanResp)
	}
}
`

var _ = fmt.Sprint
