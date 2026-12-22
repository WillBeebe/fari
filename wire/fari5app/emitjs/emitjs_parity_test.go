package emitjs_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildGen3ParityProgram(name string) *ir.Program {
	s := sp(name+".fari", 1, 1)
	p := ir.NewProgram(name)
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

func TestEmitJSGen3ParityRegressionsLiveGJS(t *testing.T) {
	prog := buildGen3ParityProgram("gen3_js")
	vr, diags := ir.Verify(prog)
	if diags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify failed on test program: %s", diags.Error())
	}
	out, err := emitjs.EmitDefault(prog)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	driver := `
const lf = M.test_let_forms(7);
const uwo = M.test_unwrap_or({ tag: "some", value: 42 }, { tag: "none" });
const sj = M.test_str_join(["a", "b", "c"], []);
const lpBreak = M.test_loop_types_and_seq_get([1, 0, 5, -1, 100], 0n, 9n);
const lpCont = M.test_loop_types_and_seq_get([1, 0, 5], 2n, 3n);
const om = M.test_omit_if_missing();
print(JSON.stringify({
  letForms: lf,
  unwrapOr: uwo,
  unwrapType: [typeof uwo[0], typeof uwo[1]],
  strJoin: [sj[0], sj[1], sj[2], sj[3].ok, Array.from(sj[3].value)],
  lpBreak: lpBreak,
  lpCont: lpCont,
  omitNone: om[0].value,
  omitSome: om[1].value,
  omitDecOk: om[2].ok,
  omitDecTag: om[2].value.tag,
}));
`
	raw := runGJSModule(t, out.JS, driver)
	var got struct {
		LetForms   []int    `json:"letForms"`
		UnwrapOr   []any    `json:"unwrapOr"`
		UnwrapType []string `json:"unwrapType"`
		StrJoin    []any    `json:"strJoin"`
		LpBreak    []int    `json:"lpBreak"`
		LpCont     []int    `json:"lpCont"`
		OmitNone   string   `json:"omitNone"`
		OmitSome   string   `json:"omitSome"`
		OmitDecOk  bool     `json:"omitDecOk"`
		OmitDecTag string   `json:"omitDecTag"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if len(got.LetForms) != 3 || got.LetForms[0] != 22 || got.LetForms[1] != 11 || got.LetForms[2] != 16 {
		t.Fatalf("unexpected ExprLet results: %+v", got.LetForms)
	}
	if got.UnwrapType[0] != "number" || got.UnwrapType[1] != "number" || got.UnwrapOr[0] != float64(42) || got.UnwrapOr[1] != float64(99) || got.UnwrapOr[2] != "fallback" {
		t.Fatalf("unexpected ExprOptionUnwrapOr results: %+v (%v)", got.UnwrapOr, got.UnwrapType)
	}
	if got.StrJoin[0] != "a-b-c" || got.StrJoin[1] != "a|b|c" || got.StrJoin[2] != "" || got.StrJoin[3] != true {
		t.Fatalf("unexpected StrJoin/HexDecode results: %+v", got.StrJoin)
	}
	if len(got.LpBreak) != 5 || got.LpBreak[0] != 77 || got.LpBreak[1] != 6 || got.LpBreak[2] != 42 || got.LpBreak[3] != 6 || got.LpBreak[4] != -1 {
		t.Fatalf("unexpected loop/seq_get (break) results: %+v", got.LpBreak)
	}
	if len(got.LpCont) != 5 || got.LpCont[0] != 104 || got.LpCont[3] != 10 || got.LpCont[4] != -1 {
		t.Fatalf("unexpected loop/seq_get (cont) results: %+v", got.LpCont)
	}
	if got.OmitNone != `{"opt_keep":null,"opt_nested":null,"req":"ok"}` {
		t.Fatalf("expected optOmit omitted and opt_nested=Some(None) kept as null, got %s", got.OmitNone)
	}
	if !strings.Contains(got.OmitSome, `"optOmit":"7"`) || !strings.Contains(got.OmitSome, `"opt_keep":"9"`) || strings.Contains(got.OmitSome, `"opt_nested"`) {
		t.Fatalf("unexpected OmitSome JSON: %s", got.OmitSome)
	}
	if !got.OmitDecOk || got.OmitDecTag != "none" {
		t.Fatalf("expected omitted Option field decode to none, got ok=%v tag=%q", got.OmitDecOk, got.OmitDecTag)
	}
}
