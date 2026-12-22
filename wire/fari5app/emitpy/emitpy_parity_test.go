package emitpy_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildGen3ParityProgramPy() *ir.Program {
	s := sp("gen3_parity.fari", 1, 1)
	p := ir.NewProgram("gen3_parity")
	errT := ir.TUtf8(0, 16)

	cfgRec := ir.TRecord("",
		ir.FieldDecl{Name: "req", Type: ir.TUtf8(0, 16), Span: s},
		ir.FieldDecl{Name: "opt_omit", JsonName: "optOmit", OmitIfMissing: true, Type: ir.TOption(ir.TInt64()), Span: s},
		ir.FieldDecl{Name: "opt_keep", OmitIfMissing: false, Type: ir.TOption(ir.TInt64()), Span: s},
		ir.FieldDecl{Name: "opt_nested", OmitIfMissing: true, Type: ir.TOption(ir.TOption(ir.TInt64())), Span: s},
	)
	p.Types = []ir.TypeDecl{
		{Name: "OmitCfg", Export: true, Body: cfgRec, Span: s},
	}

	clT := ir.TClosure("add_cap", []*ir.Type{ir.TInt32()}, ir.TInt32(), nil, 16, false,
		ir.ClosureVariant{Tag: "add_cap", EnvFields: []ir.FieldDecl{{Name: "a", Type: ir.TInt32(), Span: s}}, Span: s},
	)
	partsT := ir.TSeq(ir.TUtf8(0, 16), 0, 4)
	seqI32 := ir.TSeq(ir.TInt32(), 0, 8)
	cfgT := ir.TNamed("OmitCfg")

	p.Functions = []ir.FuncDecl{
		{
			Name: "test_let_forms", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt32(), Span: s}},
			Return: ir.TTuple(ir.TInt32(), ir.TInt32(), ir.TInt32()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "expr_res", Type: ir.TInt32(),
						Value: &ir.Expr{
							Kind: ir.ExprLet, Name: "x", Mutable: true, TypeArgs: []*ir.Type{ir.TInt32()},
							Value: ir.EBinary(ir.OpAdd, ir.EVar("n", ir.TInt32(), s), ir.EInt(10, ir.TInt32(), s), ir.TInt32(), s),
							Body: &ir.Expr{
								Kind: ir.ExprLet, Name: "x", TypeArgs: []*ir.Type{ir.TInt32()},
								Value: ir.EBinary(ir.OpAdd, ir.EVar("x", ir.TInt32(), s), ir.EInt(2, ir.TInt32(), s), ir.TInt32(), s),
								Body:  ir.EBinary(ir.OpAdd, ir.EVar("x", nil, s), ir.EInt(3, ir.TInt32(), s), nil, s),
								Type:  ir.TInt32(), Span: s,
							},
							Type: ir.TInt32(), Span: s,
						},
						Span: s,
					},
					{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{
							Kind: ir.ExprLet, Name: "a", Mutable: true, TypeArgs: []*ir.Type{ir.TInt32()},
							Value: ir.EVar("n", nil, s),
							Span:  s,
						},
						Span: s,
					},
					{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{
							Kind: ir.ExprLet, Name: "b", TypeArgs: []*ir.Type{ir.TInt32()},
							Value: ir.EInt(4, ir.TInt32(), s),
							Span:  s,
						},
						Span: s,
					},
					{
						Kind: ir.StmtAssign, Name: "a",
						Value: ir.EBinary(ir.OpAdd, ir.EVar("a", nil, s), ir.EVar("b", nil, s), nil, s),
						Span:  s,
					},
					{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{
							Kind: ir.ExprLet, Name: "fn_cap", TypeArgs: []*ir.Type{clT},
							Value: &ir.Expr{
								Kind: ir.ExprMakeClosure, ClosureTag: "add_cap",
								Captures: []ir.CaptureBinding{{Name: "a", Type: ir.TInt32(), Value: ir.EVar("a", nil, s), Span: s}},
								Params:   []ir.ParamDecl{{Name: "k", Type: ir.TInt32(), Span: s}},
								Body:     ir.EBinary(ir.OpAdd, ir.EVar("a", nil, s), ir.EVar("k", nil, s), nil, s),
								Type:     clT, Span: s,
							},
							Span: s,
						},
						Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EVar("expr_res", nil, s),
						ir.EVar("a", nil, s),
						{Kind: ir.ExprCallClosure, Target: ir.EVar("fn_cap", nil, s), Args: []*ir.Expr{ir.EInt(5, ir.TInt32(), s)}, Span: s},
					},
					Type: ir.TTuple(ir.TInt32(), ir.TInt32(), ir.TInt32()), Span: s,
				},
				Span: s,
			},
			Span: s,
		},
		{
			Name: "test_unwrap_or", Export: true,
			Params: []ir.ParamDecl{
				{Name: "some_v", Type: ir.TOption(ir.TInt32()), Span: s},
				{Name: "none_v", Type: ir.TOption(ir.TInt32()), Span: s},
			},
			Return: ir.TTuple(ir.TInt32(), ir.TInt32(), ir.TUtf8(0, 16)),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprOptionUnwrapOr, Target: ir.EVar("some_v", nil, s), Value: ir.EInt(99, ir.TInt32(), s), Span: s},
					{Kind: ir.ExprOptionUnwrapOr, Target: ir.EVar("none_v", nil, s), Value: ir.EInt(99, ir.TInt32(), s), Span: s},
					{Kind: ir.ExprOptionUnwrapOr, Target: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TUtf8(0, 16)), Span: s}, Value: ir.EStr("fallback", 16, s), Span: s},
				},
				Type: ir.TTuple(ir.TInt32(), ir.TInt32(), ir.TUtf8(0, 16)), Span: s,
			},
			Span: s,
		},
		{
			Name: "test_str_join", Export: true,
			Params: []ir.ParamDecl{
				{Name: "parts", Type: partsT, Span: s},
				{Name: "empty", Type: partsT, Span: s},
			},
			Return: ir.TTuple(ir.TUtf8(0, 128), ir.TUtf8(0, 128), ir.TUtf8(0, 128), ir.TResult(ir.TBytes(0, 8), errT)),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprStringOp, StringOp: ir.StrJoin, Args: []*ir.Expr{ir.EVar("parts", partsT, s), ir.EStr("-", 8, s)}, Type: ir.TUtf8(0, 128), Span: s},
					{Kind: ir.ExprStringOp, StringOp: ir.StrJoin, Target: ir.EVar("parts", partsT, s), Args: []*ir.Expr{ir.EStr("|", 8, s)}, Type: ir.TUtf8(0, 128), Span: s},
					{Kind: ir.ExprStringOp, StringOp: ir.StrJoin, Args: []*ir.Expr{ir.EVar("empty", partsT, s), ir.EStr("-", 8, s)}, Type: ir.TUtf8(0, 128), Span: s},
					{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexDecode, Args: []*ir.Expr{ir.EStr("6869", 8, s)}, Type: ir.TResult(ir.TBytes(0, 8), errT), Span: s},
				},
				Type: ir.TTuple(ir.TUtf8(0, 128), ir.TUtf8(0, 128), ir.TUtf8(0, 128), ir.TResult(ir.TBytes(0, 8), errT)), Span: s,
			},
			Span: s,
		},
		{
			Name: "test_loop_types_and_seq_get", Export: true,
			Params: []ir.ParamDecl{
				{Name: "xs", Type: seqI32, Span: s},
				{Name: "idx_ok", Type: ir.TUInt64(), Span: s},
				{Name: "idx_oob", Type: ir.TUInt64(), Span: s},
			},
			Return: ir.TTuple(ir.TInt32(), ir.TInt32(), ir.TInt32(), ir.TInt32(), ir.TInt32()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "fold_res", Type: ir.TInt32(),
						Value: &ir.Expr{
							Kind: ir.ExprFold, MaxSteps: 8,
							Target:  ir.EVar("xs", seqI32, s),
							Init:    ir.EInt(0, ir.TInt32(), s),
							ElemVar: "el", AccVar: "acc",
							Step: &ir.Expr{
								Kind: ir.ExprIf,
								Cond: ir.EBinary(ir.OpLt, ir.EVar("el", nil, s), ir.EInt(0, ir.TInt32(), s), nil, s),
								Then: &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EInt(77, ir.TInt32(), s), Span: s},
								Else: &ir.Expr{
									Kind: ir.ExprIf,
									Cond: ir.EBinary(ir.OpEq, ir.EVar("el", nil, s), ir.EInt(0, ir.TInt32(), s), nil, s),
									Then: &ir.Expr{Kind: ir.ExprFoldContinue, Value: ir.EInt(99, ir.TInt32(), s), Span: s},
									Else: ir.EBinary(ir.OpAdd, ir.EVar("acc", nil, s), ir.EVar("el", nil, s), nil, s),
									Span: s,
								},
								Span: s,
							},
							Type: ir.TInt32(), Span: s,
						},
						Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "rep_inferred",
						Value: &ir.Expr{
							Kind: ir.ExprRepeat, MaxIters: 8,
							Inits: []ir.LetBinding{
								{Name: "i", Type: ir.TInt32(), Value: ir.EInt(0, ir.TInt32(), s), Span: s},
								{Name: "sum", Type: ir.TInt32(), Value: ir.EInt(0, ir.TInt32(), s), Span: s},
							},
							Body: &ir.Expr{
								Kind: ir.ExprBlock,
								Stmts: []*ir.Stmt{{
									Kind: ir.StmtIf,
									Cond: ir.EBinary(ir.OpGe, ir.EVar("i", nil, s), ir.EInt(4, ir.TInt32(), s), nil, s),
									Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("sum", nil, s), Span: s}, Span: s}},
									Else: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{
										Kind: ir.ExprContinue,
										Args: []*ir.Expr{
											ir.EBinary(ir.OpAdd, ir.EVar("i", nil, s), ir.EInt(1, ir.TInt32(), s), nil, s),
											ir.EBinary(ir.OpAdd, ir.EVar("sum", nil, s), ir.EVar("i", nil, s), nil, s),
										},
										Span: s,
									}, Span: s}},
									Span: s,
								}},
								Span: s,
							},
							Span: s,
						},
						Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "rep_const_brk", Type: ir.TInt32(),
						Value: &ir.Expr{
							Kind: ir.ExprRepeat, MaxIters: 8,
							Inits: []ir.LetBinding{
								{Name: "i", Type: ir.TInt32(), Value: ir.EInt(0, ir.TInt32(), s), Span: s},
								{Name: "acc", Type: ir.TInt32(), Value: ir.EInt(0, ir.TInt32(), s), Span: s},
							},
							Body: &ir.Expr{
								Kind: ir.ExprBlock,
								Stmts: []*ir.Stmt{{
									Kind: ir.StmtIf,
									Cond: ir.EBinary(ir.OpGe, ir.EVar("acc", nil, s), ir.EInt(10, ir.TInt32(), s), nil, s),
									Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EBinary(ir.OpAdd, ir.EVar("acc", nil, s), ir.EInt(32, ir.TInt32(), s), nil, s), Span: s}, Span: s}},
									Else: []*ir.Stmt{{
										Kind: ir.StmtIf,
										Cond: ir.EBinary(ir.OpGe, ir.EVar("i", nil, s), ir.EInt(7, ir.TInt32(), s), nil, s),
										Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EInt(99, ir.TInt32(), s), Span: s}, Span: s}},
										Else: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{
											Kind: ir.ExprContinue,
											Args: []*ir.Expr{
												ir.EInt(1, ir.TInt32(), s),
												ir.EInt(10, ir.TInt32(), s),
											},
											Span: s,
										}, Span: s}},
										Span: s,
									}},
									Span: s,
								}},
								Span: s,
							},
							Type: ir.TInt32(), Span: s,
						},
						Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EVar("fold_res", nil, s),
						ir.EVar("rep_inferred", nil, s),
						ir.EVar("rep_const_brk", nil, s),
						{
							Kind: ir.ExprMatch,
							Target: &ir.Expr{
								Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet,
								Target: ir.EVar("xs", nil, s), Args: []*ir.Expr{ir.EVar("idx_ok", nil, s)},
								Span: s,
							},
							Arms: []ir.MatchArm{
								{
									Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v", Span: s}}, Span: s},
									Body:    ir.EBinary(ir.OpAdd, ir.EVar("v", nil, s), ir.EInt(5, ir.TInt32(), s), nil, s),
									Span:    s,
								},
								{Pattern: &ir.Pattern{Kind: ir.PatNone, Span: s}, Body: ir.EInt(-1, ir.TInt32(), s), Span: s},
							},
							Type: ir.TInt32(), Span: s,
						},
						{
							Kind: ir.ExprMatch,
							Target: &ir.Expr{
								Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet,
								Target: ir.EVar("xs", nil, s), Args: []*ir.Expr{ir.EVar("idx_oob", nil, s)},
								Span: s,
							},
							Arms: []ir.MatchArm{
								{
									Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v", Span: s}}, Span: s},
									Body:    ir.EBinary(ir.OpAdd, ir.EVar("v", nil, s), ir.EInt(5, ir.TInt32(), s), nil, s),
									Span:    s,
								},
								{Pattern: &ir.Pattern{Kind: ir.PatNone, Span: s}, Body: ir.EInt(-1, ir.TInt32(), s), Span: s},
							},
							Type: ir.TInt32(), Span: s,
						},
					},
					Type: ir.TTuple(ir.TInt32(), ir.TInt32(), ir.TInt32(), ir.TInt32(), ir.TInt32()), Span: s,
				},
				Span: s,
			},
			Span: s,
		},
		{
			Name: "test_omit_if_missing", Export: true,
			Return: ir.TTuple(ir.TResult(ir.TUtf8(0, 128), errT), ir.TResult(ir.TUtf8(0, 128), errT), ir.TResult(ir.TOption(ir.TInt64()), errT)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "cfg_none", Type: cfgT,
						Value: &ir.Expr{
							Kind: ir.ExprRecord, TypeName: "OmitCfg",
							Fields: []ir.FieldInit{
								{Name: "req", Value: ir.EStr("ok", 16, s), Span: s},
								{Name: "opt_omit", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: s}, Span: s},
								{Name: "opt_keep", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: s}, Span: s},
								{Name: "opt_nested", Value: &ir.Expr{Kind: ir.ExprOptionSome, Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: s}, Type: ir.TOption(ir.TOption(ir.TInt64())), Span: s}, Span: s},
							},
							Type: cfgT, Span: s,
						},
						Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "cfg_some", Type: cfgT,
						Value: &ir.Expr{
							Kind: ir.ExprRecord, TypeName: "OmitCfg",
							Fields: []ir.FieldInit{
								{Name: "req", Value: ir.EStr("ok", 16, s), Span: s},
								{Name: "opt_omit", Value: &ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EInt(7, ir.TInt64(), s), Type: ir.TOption(ir.TInt64()), Span: s}, Span: s},
								{Name: "opt_keep", Value: &ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EInt(9, ir.TInt64(), s), Type: ir.TOption(ir.TInt64()), Span: s}, Span: s},
								{Name: "opt_nested", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TOption(ir.TInt64())), Span: s}, Span: s},
							},
							Type: cfgT, Span: s,
						},
						Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "enc_none", Type: ir.TResult(ir.TUtf8(0, 128), errT),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Target: ir.EVar("cfg_none", cfgT, s), Type: ir.TResult(ir.TUtf8(0, 128), errT), Span: s},
						Span:  s,
					},
					{
						Kind: ir.StmtLet, Name: "enc_some", Type: ir.TResult(ir.TUtf8(0, 128), errT),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Target: ir.EVar("cfg_some", cfgT, s), Type: ir.TResult(ir.TUtf8(0, 128), errT), Span: s},
						Span:  s,
					},
					{
						Kind: ir.StmtLet, Name: "dec_omit", Type: ir.TResult(ir.TOption(ir.TInt64()), errT),
						Value: &ir.Expr{
							Kind: ir.ExprMatch,
							Target: &ir.Expr{
								Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
								Value: ir.EStr(`{"opt_keep":null,"opt_nested":null,"req":"ok"}`, 128, s),
								Type:  ir.TResult(cfgT, errT), Span: s,
							},
							Arms: []ir.MatchArm{
								{
									Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "d", Span: s}}, Span: s},
									Body: &ir.Expr{
										Kind:  ir.ExprResultOk,
										Value: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("d", cfgT, s), Field: "opt_omit", Type: ir.TOption(ir.TInt64()), Span: s},
										Type:  ir.TResult(ir.TOption(ir.TInt64()), errT), Span: s,
									},
									Span: s,
								},
								{
									Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "e", Span: s}}, Span: s},
									Body:    &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EVar("e", errT, s), Type: ir.TResult(ir.TOption(ir.TInt64()), errT), Span: s},
									Span:    s,
								},
							},
							Type: ir.TResult(ir.TOption(ir.TInt64()), errT), Span: s,
						},
						Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EVar("enc_none", ir.TResult(ir.TUtf8(0, 128), errT), s),
						ir.EVar("enc_some", ir.TResult(ir.TUtf8(0, 128), errT), s),
						ir.EVar("dec_omit", ir.TResult(ir.TOption(ir.TInt64()), errT), s),
					},
					Type: ir.TTuple(ir.TResult(ir.TUtf8(0, 128), errT), ir.TResult(ir.TUtf8(0, 128), errT), ir.TResult(ir.TOption(ir.TInt64()), errT)),
					Span: s,
				},
				Span: s,
			},
			Span: s,
		},
	}
	return p
}

func TestCrossTargetGen3ParityRegressionsJSAndPython(t *testing.T) {
	prog := buildGen3ParityProgramPy()
	vr, diags := ir.Verify(prog)
	if diags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify failed on test program: %s", diags.Error())
	}

	// Verify reference eval oracle agrees on let/unwrap_or/str_join/loop/omit_if_missing semantics.
	if res, err := eval.EvalFunc(prog, "test_let_forms", []eval.Value{eval.Int32Val(7)}, nil); err != nil ||
		len(res.Value.Elems) != 3 || res.Value.Elems[0].IntVal != 22 || res.Value.Elems[1].IntVal != 11 || res.Value.Elems[2].IntVal != 16 {
		t.Fatalf("eval.EvalFunc test_let_forms unexpected: res=%+v err=%v", res, err)
	}
	if res, err := eval.EvalFunc(prog, "test_unwrap_or", []eval.Value{eval.OptionSome(eval.Int32Val(42)), eval.OptionNone()}, nil); err != nil ||
		len(res.Value.Elems) != 3 || res.Value.Elems[0].IntVal != 42 || res.Value.Elems[1].IntVal != 99 || res.Value.Elems[2].StrVal != "fallback" {
		t.Fatalf("eval.EvalFunc test_unwrap_or unexpected: res=%+v err=%v", res, err)
	}
	if res, err := eval.EvalFunc(prog, "test_str_join", []eval.Value{
		eval.SeqVal(4, eval.StringVal("a"), eval.StringVal("b"), eval.StringVal("c")),
		eval.SeqVal(4),
	}, nil); err != nil || res.Value.Elems[0].StrVal != "a-b-c" || res.Value.Elems[1].StrVal != "a|b|c" || res.Value.Elems[2].StrVal != "" {
		t.Fatalf("eval.EvalFunc test_str_join unexpected: res=%+v err=%v", res, err)
	}
	if res, err := eval.EvalFunc(prog, "test_loop_types_and_seq_get", []eval.Value{
		eval.SeqVal(8, eval.Int32Val(1), eval.Int32Val(0), eval.Int32Val(5), eval.Int32Val(-1), eval.Int32Val(100)),
		eval.UInt64Val(0), eval.UInt64Val(9),
	}, nil); err != nil || len(res.Value.Elems) != 5 || res.Value.Elems[0].IntVal != 77 || res.Value.Elems[1].IntVal != 6 || res.Value.Elems[2].IntVal != 42 || res.Value.Elems[3].IntVal != 6 || res.Value.Elems[4].IntVal != -1 {
		t.Fatalf("eval.EvalFunc test_loop_types_and_seq_get unexpected: res=%+v err=%v", res, err)
	}
	if res, err := eval.EvalFunc(prog, "test_omit_if_missing", nil, nil); err != nil {
		t.Fatalf("eval.EvalFunc test_omit_if_missing error: %v", err)
	} else {
		if !res.Value.Elems[0].IsOk || res.Value.Elems[0].Inner == nil {
			t.Fatalf("eval enc_none unexpected: %+v", res.Value.Elems[0])
		}
		if encNone := res.Value.Elems[0].Inner.StrVal; encNone != `{"opt_keep":null,"opt_nested":null,"req":"ok"}` {
			t.Fatalf("eval enc_none unexpected: %s", encNone)
		}
	}

	outJS, err := emitjs.EmitDefault(prog)
	if err != nil {
		t.Fatalf("emitjs failed: %v", err)
	}
	outPy, err := emitpy.EmitDefault(prog)
	if err != nil {
		t.Fatalf("emitpy failed: %v", err)
	}

	jsOut := runGJSModule(t, outJS.JS, `
const lf = M.test_let_forms(7);
const uwo = M.test_unwrap_or({ tag: "some", value: 42 }, { tag: "none" });
const sj = M.test_str_join(["a", "b", "c"], []);
const lpBreak = M.test_loop_types_and_seq_get([1, 0, 5, -1, 100], 0n, 9n);
const lpCont = M.test_loop_types_and_seq_get([1, 0, 5], 2n, 3n);
const om = M.test_omit_if_missing();
print(JSON.stringify({
  letForms: lf,
  unwrapOr: uwo,
  strJoin: [sj[0], sj[1], sj[2], sj[3].ok, Array.from(sj[3].value)],
  lpBreak: lpBreak,
  lpCont: lpCont,
  omitNone: om[0].value,
  omitSomeHasOmit: om[1].value.includes('"optOmit"'),
  omitSomeHasNested: om[1].value.includes('"opt_nested"'),
  omitDec: [om[2].ok, om[2].value.tag],
}));
`)
	pyOut := runPythonModule(t, outPy.Py, `
lf = M.test_let_forms(7)
uwo = M.test_unwrap_or(M.FariSome(42), M.FariNone())
sj = M.test_str_join(["a", "b", "c"], [])
lp_break = M.test_loop_types_and_seq_get([1, 0, 5, -1, 100], 0, 9)
lp_cont = M.test_loop_types_and_seq_get([1, 0, 5], 2, 3)
om = M.test_omit_if_missing()
print(json.dumps({
    "letForms": list(lf),
    "unwrapOr": list(uwo),
    "strJoin": [sj[0], sj[1], sj[2], isinstance(sj[3], M.FariOk), list(sj[3].value)],
    "lpBreak": list(lp_break),
    "lpCont": list(lp_cont),
    "omitNone": om[0].value,
    "omitSomeHasOmit": '"optOmit"' in om[1].value,
    "omitSomeHasNested": '"opt_nested"' in om[1].value,
    "omitDec": [isinstance(om[2], M.FariOk), om[2].value.tag],
}, separators=(",", ":")))
`)
	if jsOut != pyOut {
		t.Fatalf("Gen-3 differential JS vs Python mismatch:\nJS: %s\nPy: %s", jsOut, pyOut)
	}
	var got struct {
		LetForms          []int  `json:"letForms"`
		UnwrapOr          []any  `json:"unwrapOr"`
		StrJoin           []any  `json:"strJoin"`
		LpBreak           []int  `json:"lpBreak"`
		LpCont            []int  `json:"lpCont"`
		OmitNone          string `json:"omitNone"`
		OmitSomeHasOmit   bool   `json:"omitSomeHasOmit"`
		OmitSomeHasNested bool   `json:"omitSomeHasNested"`
		OmitDec           []any  `json:"omitDec"`
	}
	if err := json.Unmarshal([]byte(pyOut), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", pyOut, err)
	}
	if got.OmitNone != `{"opt_keep":null,"opt_nested":null,"req":"ok"}` || !got.OmitSomeHasOmit || got.OmitSomeHasNested || !strings.HasPrefix(pyOut, "{") {
		t.Fatalf("unexpected OmitIfMissing parity values: %+v", got)
	}
}
