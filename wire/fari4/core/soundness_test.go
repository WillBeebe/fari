package core

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

func TestG1toG5SoundnessAndInterpParity(t *testing.T) {
	prof := spec.DefaultProfile()
	deps := testDeps()

	// G1: IFC implicit-flow bypass on early `return`, fallthrough, and closure return (Check & Recheck).
	t.Run("G1_IFC_early_return_and_fallthrough_F4_FLOW", func(t *testing.T) {
		secBoolAST := &spec.LabeledTypeExpr{
			Inner: namedT("Bool"),
			Label: spec.LabelAST{Readers: []string{"alice"}},
		}

		// Check rejects early-return leak: `if s { return true }; return false` -> Bool.
		fEarly := &spec.File{
			Module: "g1_early",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_early",
				Args: []spec.FieldAST{{Name: "s", Type: secBoolAST}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: ident("s"),
						Then: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fEarly, prof, spec.ErrFlow)

		// Check rejects fallthrough leak: `if s { return true }; false` -> Bool.
		fFall := &spec.File{
			Module: "g1_fall",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_fall",
				Args: []spec.FieldAST{{Name: "s", Type: secBoolAST}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: ident("s"),
						Then: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
						Span: sp(2),
					},
					&spec.ExprStmt{Expr: &spec.BoolLitExpr{Value: false, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fFall, prof, spec.ErrFlow)

		// Check rejects closure implicit-flow leak: `fn(s: Bool@alice) -> Bool { if s { return true }; return false }`.
		fClosure := &spec.File{
			Module: "g1_closure",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "mk_leak",
				Ret:  &spec.FnTypeExpr{Params: []spec.TypeExpr{secBoolAST}, Ret: namedT("Bool"), Span: sp(1)},
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.ClosureExpr{
						Params: []spec.FieldAST{{Name: "s", Type: secBoolAST}},
						Ret:    namedT("Bool"),
						Stmts: []spec.Stmt{
							&spec.IfStmt{
								Cond: ident("s"),
								Then: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)}},
								Span: sp(3),
							},
							&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(4)}, Span: sp(4)},
						},
						Span: sp(2),
					},
					Span: sp(2),
				}},
				Span: sp(1),
			}},
		}
		assertReject(t, fClosure, prof, spec.ErrFlow)

		// Nearby positive baseline: returning Bool@alice passes BOTH Check and Recheck cleanly!
		fOK := &spec.File{
			Module: "g1_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "ok_branch",
				Args: []spec.FieldAST{{Name: "s", Type: secBoolAST}},
				Ret:  secBoolAST,
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: ident("s"),
						Then: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fOK, prof)

		// Direct Recheck mutation: crafted IR with `if s { return true }; return false` returning public Bool -> F4-FLOW!
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		secBoolTy := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
		modMut := &spec.ModuleIR{
			Module:  "g1_mut",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "leak_ir",
				Args: []spec.ParamIR{{Name: "s", Type: secBoolTy, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IRIf{
							Cond: &spec.IRVar{Name: "s", Type: secBoolTy, Span: sp(2)},
							Then: &spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(3)}, Type: boolTy, Span: sp(3)},
							Else: &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)},
							Type: unitTy,
							Span: sp(2),
						},
						&spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(4)}, Type: boolTy, Span: sp(4)},
					},
					Type: boolTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modMut, deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected Recheck F4-FLOW on implicit-flow IRReturn, got: %s", rd.Error())
		}
	})

	// G2: recheckSafeSubtype rejects TBytes narrowing and symbolic Quantity/Fin/Seq narrowing -> F4-BOUND.
	t.Run("G2_recheckSafeSubtype_TBytes_and_symbolic_bounds_F4_BOUND", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		mkCoerceMod := func(name string, params []spec.Binder, where []spec.Predicate, fromTy, toTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "g2_" + name,
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name:   name,
					Params: params,
					Where:  where,
					Args:   []spec.ParamIR{{Name: "x", Type: fromTy, Span: sp(1)}},
					Ret:    toTy,
					Body: &spec.IRReturn{
						Value: &spec.IRCoerce{
							Value: &spec.IRVar{Name: "x", Type: fromTy, Span: sp(2)},
							From:  fromTy,
							To:    toTy,
							Span:  sp(2),
						},
						Type: toTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}

		// (a) Bytes<0, 100> -> Bytes<10, 10> -> F4-BOUND!
		bytesWide := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(100)}
		bytesNarrow := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(10), High: spec.NatConst(10)}
		if rd := Recheck(mkCoerceMod("bytes_narrow", nil, nil, bytesWide, bytesNarrow), deps, prof); !rd.HasCode(spec.ErrBound) {
			t.Fatalf("expected F4-BOUND on Bytes<0,100> -> Bytes<10,10>, got: %s", rd.Error())
		}

		// (a2) Ascii<0, 64> -> Ascii<8, 8> -> F4-BOUND!
		asciiWide := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(0), High: spec.NatConst(64)}
		asciiNarrow := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(8), High: spec.NatConst(8)}
		if rd := Recheck(mkCoerceMod("ascii_narrow", nil, nil, asciiWide, asciiNarrow), deps, prof); !rd.HasCode(spec.ErrBound) {
			t.Fatalf("expected F4-BOUND on Ascii<0,64> -> Ascii<8,8>, got: %s", rd.Error())
		}

		// Nearby positive baseline: Bytes<4, 8> -> Bytes<0, 64> -> passes Recheck cleanly!
		bytesMid := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(4), High: spec.NatConst(8)}
		bytesCap := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(64)}
		if rd := Recheck(mkCoerceMod("bytes_widen_ok", nil, nil, bytesMid, bytesCap), deps, prof); rd.HasErrors() {
			t.Fatalf("expected safe Bytes<4,8> -> Bytes<0,64> widening to pass, got: %s", rd.Error())
		}

		// (b1) Symbolic Range<0, N> -> Fin<0> -> F4-BOUND!
		nBinder := []spec.Binder{{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}}}
		rangeN := spec.NewRange(spec.NatConst(0), spec.NatVar("N"))
		fin0 := &spec.TFin{N: spec.NatConst(0)}
		if rd := Recheck(mkCoerceMod("sym_fin0", nBinder, nil, rangeN, fin0), deps, prof); !rd.HasCode(spec.ErrBound) {
			t.Fatalf("expected F4-BOUND on Range<0,N> -> Fin<0>, got: %s", rd.Error())
		}

		// (b2) Symbolic Range<0, N> -> Range<10, 10> -> F4-BOUND!
		range10 := spec.NewRange(spec.NatConst(10), spec.NatConst(10))
		if rd := Recheck(mkCoerceMod("sym_range", nBinder, nil, rangeN, range10), deps, prof); !rd.HasCode(spec.ErrBound) {
			t.Fatalf("expected F4-BOUND on Range<0,N> -> Range<10,10>, got: %s", rd.Error())
		}

		// (b3) Symbolic Seq<Bool, 0, N> -> Seq<Bool, 1, 1> -> F4-BOUND!
		seqN := &spec.TSeq{Elem: boolTy, Low: spec.NatConst(0), High: spec.NatVar("N")}
		seq1 := &spec.TSeq{Elem: boolTy, Low: spec.NatConst(1), High: spec.NatConst(1)}
		if rd := Recheck(mkCoerceMod("sym_seq", nBinder, nil, seqN, seq1), deps, prof); !rd.HasCode(spec.ErrBound) {
			t.Fatalf("expected F4-BOUND on Seq<Bool,0,N> -> Seq<Bool,1,1>, got: %s", rd.Error())
		}

		// Nearby positive baseline: symbolic Seq<Bool, 0, N> -> Seq<Bool, 0, 10> with `where N <= 10` passes!
		conN10 := spec.CLeq(spec.NatVar("N"), spec.NatConst(10))
		seq10 := &spec.TSeq{Elem: boolTy, Low: spec.NatConst(0), High: spec.NatConst(10)}
		if rd := Recheck(mkCoerceMod("sym_seq_ok", nBinder, []spec.Predicate{{Constraint: &conN10}}, seqN, seq10), deps, prof); rd.HasErrors() {
			t.Fatalf("expected proven symbolic Seq<Bool,0,N> -> Seq<Bool,0,10> to pass, got: %s", rd.Error())
		}
	})

	// G3: Check properly tracks resources & exits in encore, using, and short-circuit and/or -> F4-USE.
	t.Run("G3_encore_using_and_or_resource_and_exit_tracking_F4_USE", func(t *testing.T) {
		// G3(a): Double-await across `encore 0` -> F4-USE in Check!
		fEncoreBad := &spec.File{
			Module: "g3a_bad",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "dbl_encore",
				Args:    []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
				Body: []spec.Stmt{
					&spec.EncoreStmt{
						Retries: 0,
						Body: []spec.Stmt{
							&spec.BindStmt{Pattern: &spec.WildPat{}, Value: call("await", ident("t")), Span: sp(2)},
						},
						Span: sp(2),
					},
					&spec.BindStmt{Pattern: &spec.WildPat{}, Value: call("await", ident("t")), Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fEncoreBad, prof, spec.ErrUse)

		// G3(a) nearby positive: single await inside `encore 0` passes BOTH Check and Recheck!
		fEncoreOK := &spec.File{
			Module: "g3a_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "ok_encore",
				Args:    []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
				Body: []spec.Stmt{
					&spec.EncoreStmt{
						Retries: 0,
						Body: []spec.Stmt{
							&spec.BindStmt{Pattern: &spec.WildPat{}, Value: call("await", ident("t")), Span: sp(2)},
						},
						Span: sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fEncoreOK, prof)

		// G3(b): Leaked linear Ticket created inside `using` body -> F4-USE in Check!
		fUsingLeak := &spec.File{
			Module: "g3b_leak",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_using",
				Args: []spec.FieldAST{
					{Name: "w", Type: namedT("Answer", argRaw("C"), argRaw("q1"))},
					{Name: "pm", Type: namedT("SendPermit", argRaw("S"))},
				},
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "send", Index: "S"}}},
				Body: []spec.Stmt{
					&spec.UsingStmt{
						Name:  "u",
						Value: ident("w"),
						Body: []spec.Stmt{
							&spec.BindStmt{Pattern: &spec.VarPat{Name: "t"}, Value: call("submit", &spec.BoolLitExpr{Value: true}, ident("pm")), Span: sp(3)},
						},
						Span: sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fUsingLeak, prof, spec.ErrUse)

		// G3(b) nearby positive: `using t = submit(...) {}` closes its own slot cleanly!
		fUsingOK := &spec.File{
			Module: "g3b_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "ok_using",
				Args:    []spec.FieldAST{{Name: "pm", Type: namedT("SendPermit", argRaw("S"))}},
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "send", Index: "S"}}},
				Body: []spec.Stmt{
					&spec.UsingStmt{
						Name:  "t",
						Value: call("submit", &spec.BoolLitExpr{Value: true}, ident("pm")),
						Body:  nil,
						Span:  sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fUsingOK, prof)

		// G3(c1): Short-circuit `flag and try(res_with_linear_err)` leaks linear error on FailExit -> F4-USE!
		fAndTry := &spec.File{
			Module: "g3c_try",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "short_try",
				Args: []spec.FieldAST{
					{Name: "flag", Type: namedT("Bool")},
					{Name: "res", Type: namedT("Result", argT(namedT("Bool")), argT(namedT("Ticket")))},
				},
				Ret:     namedT("Bool"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "fail"}}},
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.BinaryExpr{
						Op:    "and",
						Left:  ident("flag"),
						Right: &spec.UnaryExpr{Op: "try", Expr: ident("res"), Span: sp(2)},
						Span:  sp(2),
					},
					Span: sp(2),
				}},
				Span: sp(1),
			}},
		}
		assertReject(t, fAndTry, prof, spec.ErrUse)

		// G3(c2): Short-circuit `flag and consume_tkt(t)` inconsistently consumes linear Ticket -> F4-USE!
		fAndLin := &spec.File{
			Module: "g3c_lin",
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Name:    "consume_tkt",
					Args:    []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
					Ret:     namedT("Bool"),
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
					Body: []spec.Stmt{
						&spec.BindStmt{Pattern: &spec.WildPat{}, Value: call("await", ident("t")), Span: sp(1)},
						&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)},
					},
					Span: sp(1),
				},
				&spec.RefrainDecl{
					Name: "short_lin",
					Args: []spec.FieldAST{
						{Name: "flag", Type: namedT("Bool")},
						{Name: "t", Type: namedT("Ticket")},
					},
					Ret:     namedT("Bool"),
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
					Body: []spec.Stmt{&spec.ReturnStmt{
						Value: &spec.BinaryExpr{
							Op:    "and",
							Left:  ident("flag"),
							Right: call("consume_tkt", ident("t")),
							Span:  sp(4),
						},
						Span: sp(4),
					}},
					Span: sp(3),
				},
			},
		}
		assertReject(t, fAndLin, prof, spec.ErrUse)

		// G3(c) nearby positive: `flag and other` on reusable Bools passes both Check and Recheck!
		fAndOK := &spec.File{
			Module: "g3c_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "short_ok",
				Args: []spec.FieldAST{
					{Name: "flag", Type: namedT("Bool")},
					{Name: "other", Type: namedT("Bool")},
				},
				Ret: namedT("Bool"),
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.BinaryExpr{Op: "and", Left: ident("flag"), Right: ident("other"), Span: sp(2)},
					Span:  sp(2),
				}},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fAndOK, prof)
	})

	// G4: Fallthrough refrain with unspent affine Answer wraps result in IRLet("$ret") so final step is NOT IRDrop!
	t.Run("G4_fallthrough_affine_drop_preserves_return_value", func(t *testing.T) {
		fBool := &spec.File{
			Module: "g4_bool",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "drop_aff_bool",
				Args: []spec.FieldAST{{Name: "a", Type: namedT("Answer", argRaw("C"), argRaw("q1"))}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{&spec.ExprStmt{Expr: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
				Span: sp(1),
			}},
		}
		modBool := assertAdmit(t, fBool, prof)
		letNode, okL := modBool.Refrains[0].Body.(*spec.IRLet)
		if !okL || letNode.Name != "$ret" {
			t.Fatalf("expected IRLet($ret) wrapper for fallthrough affine drop, got %T", modBool.Refrains[0].Body)
		}
		seqNode, okS := letNode.Body.(*spec.IRSeq)
		if !okS || len(seqNode.Steps) < 2 {
			t.Fatalf("expected IRSeq with drop + $ret return step, got %T", letNode.Body)
		}
		if _, okLast := seqNode.Steps[len(seqNode.Steps)-1].(*spec.IRVar); !okLast {
			t.Fatalf("expected final IRSeq step to be IRVar($ret), got %T", seqNode.Steps[len(seqNode.Steps)-1])
		}

		// Linear return value (Ticket) with unspent affine Answer: final step must be IRMove($ret)!
		fLin := &spec.File{
			Module: "g4_lin",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "drop_aff_lin",
				Args: []spec.FieldAST{
					{Name: "a", Type: namedT("Answer", argRaw("C"), argRaw("q1"))},
					{Name: "t", Type: namedT("Ticket")},
				},
				Ret:  namedT("Ticket"),
				Body: []spec.Stmt{&spec.ExprStmt{Expr: ident("t"), Span: sp(2)}},
				Span: sp(1),
			}},
		}
		modLin := assertAdmit(t, fLin, prof)
		letLin, okLL := modLin.Refrains[0].Body.(*spec.IRLet)
		if !okLL || letLin.Name != "$ret" {
			t.Fatalf("expected IRLet($ret) wrapper for linear return + affine drop, got %T", modLin.Refrains[0].Body)
		}
		seqLin, okSL := letLin.Body.(*spec.IRSeq)
		if !okSL || len(seqLin.Steps) < 2 {
			t.Fatalf("expected IRSeq with drop + IRMove($ret), got %T", letLin.Body)
		}
		if _, okLast := seqLin.Steps[len(seqLin.Steps)-1].(*spec.IRMove); !okLast {
			t.Fatalf("expected final IRSeq step to be IRMove($ret), got %T", seqLin.Steps[len(seqLin.Steps)-1])
		}

		// Recheck rejects clobbered trailing IRDrop after Bool expression in IRSeq!
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		ansTy := &spec.TAnswer{Circuit: "C", FrameID: "q1"}
		badSeqMod := &spec.ModuleIR{
			Module:  "g4_bad_seq",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "clobbered_seq",
				Args: []spec.ParamIR{{Name: "a", Type: ansTy, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(2)},
						&spec.IRDrop{Name: "a", Origin: "param#a", Type: unitTy, Span: sp(2)},
					},
					Type: boolTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(badSeqMod, deps, prof); !rd.HasCode(spec.ErrType) {
			t.Fatalf("expected Recheck F4-TYPE on IRSeq whose final step is IRDrop instead of Bool, got: %s", rd.Error())
		}
	})

	// G5: `mod` enforces dimension equality in BOTH Check and Recheck (`10ms mod 3KiB` -> F4-UNIT).
	t.Run("G5_mod_dimension_mismatch_F4_UNIT", func(t *testing.T) {
		// Check rejects `10ms mod 3KiB` with F4-UNIT.
		fModBad := &spec.File{
			Module: "g5_bad",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "bad_mod",
				Ret:  namedT("Quantity", argRaw("ms"), argN("0"), argN("1000")),
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.BinaryExpr{Op: "mod", Left: intLit("10", "ms"), Right: intLit("3", "KiB"), Span: sp(2)},
					Span:  sp(2),
				}},
				Span: sp(1),
			}},
		}
		assertReject(t, fModBad, prof, spec.ErrUnit)

		// Nearby positive baseline: `10ms mod 3ms` admitted by BOTH Check and Recheck!
		fModOK := &spec.File{
			Module: "g5_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "ok_mod",
				Ret:  namedT("Quantity", argRaw("ms"), argN("0"), argN("1000")),
				Body: []spec.Stmt{&spec.ReturnStmt{
					Value: &spec.BinaryExpr{Op: "mod", Left: intLit("10", "ms"), Right: intLit("3", "ms"), Span: sp(2)},
					Span:  sp(2),
				}},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fModOK, prof)

		// Direct Recheck mutation: crafted `IRPrim{Op: "mod", Args: [10ms, 3KiB]}` -> F4-UNIT!
		ms10 := &spec.TQuantity{Dim: spec.DimBase(spec.DimBaseMS), Low: spec.NatConst(10), High: spec.NatConst(10)}
		bytes3 := &spec.TQuantity{Dim: spec.DimBase(spec.DimBaseBytes), Low: spec.NatConst(3072), High: spec.NatConst(3072)}
		modPrim := &spec.ModuleIR{
			Module:  "g5_mut",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "bad_mod_ir",
				Ret:  ms10,
				Body: &spec.IRReturn{
					Value: &spec.IRPrim{
						Op: "mod",
						Args: []spec.ExprIR{
							&spec.IRConst{Kind: spec.ConstInt, Uint: 10, Dim: spec.DimBase(spec.DimBaseMS), Type: ms10, Span: sp(2)},
							&spec.IRConst{Kind: spec.ConstInt, Uint: 3072, Dim: spec.DimBase(spec.DimBaseBytes), Type: bytes3, Span: sp(2)},
						},
						Type: ms10,
						Span: sp(2),
					},
					Type: ms10,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modPrim, deps, prof); !rd.HasCode(spec.ErrUnit) {
			t.Fatalf("expected Recheck F4-UNIT on 10ms mod 3KiB, got: %s", rd.Error())
		}
	})
}

func TestPhase1aTypesLinearitySoundness(t *testing.T) {
	prof := spec.DefaultProfile()
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	unitTy := &spec.TPrim{Kind: spec.PrimUnit}
	secBoolAST := &spec.LabeledTypeExpr{
		Inner: namedT("Bool"),
		Label: spec.LabelAST{Readers: []string{"alice"}},
	}

	// 1. Shadowing a refinement variable must purge prior Phi facts (prevent ex-falso via val#n==1 && val#n==2).
	t.Run("1_shadowed_phi_facts_purged_F4_BOUND", func(t *testing.T) {
		fBad := &spec.File{
			Module: "shadow_ex_falso",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "bad",
				Args: []spec.FieldAST{{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.BindStmt{Pattern: &spec.VarPat{Name: "n"}, Type: namedT("Quantity", argRaw("One"), argN("1"), argN("1")), Value: intLit("1", ""), Span: sp(2)},
					&spec.BindStmt{Pattern: &spec.VarPat{Name: "n"}, Type: namedT("Quantity", argRaw("One"), argN("2"), argN("2")), Value: intLit("2", ""), Span: sp(3)},
					&spec.ReturnStmt{Value: call("first_of", ident("xs")), Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fBad, prof, spec.ErrBound)

		// Shadowing an empty/unknown Window with a known Vec<Bool, 4> admits first_of(xs).
		fOK := &spec.File{
			Module: "shadow_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "ok",
				Args: []spec.FieldAST{
					{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
					{Name: "v", Type: namedT("Vec", argT(namedT("Bool")), argN("4"))},
				},
				Ret: namedT("Bool"),
				Body: []spec.Stmt{
					&spec.BindStmt{Pattern: &spec.VarPat{Name: "xs"}, Value: ident("v"), Span: sp(2)},
					&spec.ReturnStmt{Value: call("first_of", ident("xs")), Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fOK, prof)
	})

	// 2. TExists.Where equality, alpha-renaming, capture-avoiding subst, and skolem escape via TMeta.
	t.Run("2_texists_where_alpha_capture_and_skolem_escape", func(t *testing.T) {
		cGe1N := spec.CLeq(spec.NatConst(1), spec.NatVar("N"))
		cGe1M := spec.CLeq(spec.NatConst(1), spec.NatVar("M"))
		cGe2M := spec.CLeq(spec.NatConst(2), spec.NatVar("M"))
		ex1N := &spec.TExists{
			Binder: spec.Binder{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &cGe1N}},
			Body:   &spec.TSeq{Elem: boolTy, Low: spec.NatVar("N"), High: spec.NatVar("N")},
		}
		ex1M := &spec.TExists{
			Binder: spec.Binder{Name: "M", Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &cGe1M}},
			Body:   &spec.TSeq{Elem: boolTy, Low: spec.NatVar("M"), High: spec.NatVar("M")},
		}
		ex2M := &spec.TExists{
			Binder: spec.Binder{Name: "M", Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &cGe2M}},
			Body:   &spec.TSeq{Elem: boolTy, Low: spec.NatVar("M"), High: spec.NatVar("M")},
		}
		if !spec.EqualType(ex1N, ex1M) || !alphaEqualType(ex1N, ex1M) {
			t.Fatal("expected alpha-equivalent TExists with matching Where to compare equal")
		}
		if spec.EqualType(ex1N, ex2M) || alphaEqualType(ex1N, ex2M) {
			t.Fatal("expected TExists with different Where constraints not to compare equal")
		}

		// Capture avoidance in substMap.applyType: [T := a] (exists a: Data. (T, a)) must NOT collapse to (a, a).
		aVar := &spec.TVar{Name: "a", Kind: spec.Kind{Tag: spec.KindData}, Use: spec.UseReusable}
		tVar := &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}, Use: spec.UseReusable}
		innerEx := &spec.TExists{
			Binder: spec.Binder{Name: "a", Kind: spec.Kind{Tag: spec.KindData}},
			Where:  []spec.Predicate{{Kind: spec.PredCopy, TypeArg: aVar}},
			Body:   &spec.TTuple{Elems: []spec.Type{tVar, aVar}},
		}
		sub := newSubstMap()
		sub.bind("T", spec.StaticVal{Kind: spec.Kind{Tag: spec.KindData}, Type: aVar})
		applied, okEx := sub.applyType(innerEx).(*spec.TExists)
		if !okEx {
			t.Fatalf("expected TExists, got %T", applied)
		}
		tt, okT := applied.Body.(*spec.TTuple)
		if !okT || len(tt.Elems) != 2 || spec.EqualType(tt.Elems[0], tt.Elems[1]) {
			t.Fatalf("expected capture-avoiding alpha rename keeping distinct vars, got %s", applied)
		}

		// Skolem escape in unify: outer TMeta (level 0) unified against inner open skolem (level 1) -> F4-ESCAPE.
		c := newChecker(nil, testDeps(), prof)
		defer c.releaseAux()
		outerMeta := c.freshMeta(spec.Kind{Tag: spec.KindType})
		c.skolemDepth++
		sk := c.freshSkolem("S")
		c.registerSkolem(sk, c.skolemDepth)
		skVar := &spec.TVar{Name: sk, Kind: spec.Kind{Tag: spec.KindType}, Skolem: true}
		if d := c.unify(outerMeta, skVar, newStaticEnv(nil), nil, sp(1)); d == nil || d.Code != spec.ErrEscape {
			t.Fatalf("expected F4-ESCAPE unifying outer TMeta with inner skolem, got: %v", d)
		}
	})

	// 3. PredData cycle guard (arg-keyed + backtrack) and recursive IsData(*TRecord).
	t.Run("3_preddata_cycle_guard_and_record_isdata", func(t *testing.T) {
		badRec := &spec.TRecord{Fields: []spec.RowField{{Name: "t", Type: &spec.TTicket{}}}}
		if spec.IsData(badRec) {
			t.Fatal("expected TRecord with Ticket field to fail spec.IsData")
		}
		goodRec := &spec.TRecord{Fields: []spec.RowField{{Name: "b", Type: boolTy}}}
		if !spec.IsData(goodRec) {
			t.Fatal("expected TRecord with Bool field to pass spec.IsData")
		}

		// Recursive parameterized choice checked on Data arg (Bool) then non-Data arg (Ticket):
		// arg-keyed + backtrack visited guard must accept RecTree<Bool> and reject RecTree<Ticket> (F4-KIND)!
		wrapDecl := &spec.ChoiceDecl{
			Name:   "RecTree",
			Params: []spec.BinderAST{binder("T", "Type")},
			Variants: []spec.VariantAST{
				{Name: "Leaf", Payload: []spec.PayloadAST{{Type: namedT("T"), Span: sp(1)}}, Span: sp(1)},
				{Name: "Node", Payload: []spec.PayloadAST{
					{Type: namedT("RecTree", argT(namedT("T"))), Span: sp(2)},
					{Type: namedT("RecTree", argT(namedT("T"))), Span: sp(2)},
				}, Span: sp(2)},
			},
			Span: sp(1),
		}
		needDataDecl := &spec.RefrainDecl{
			Name:   "need_data",
			Params: []spec.BinderAST{binder("X", "Data")},
			Ret:    namedT("Unit"),
			Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(1)}, Span: sp(1)}},
			Span:   sp(1),
		}
		fOKData := &spec.File{
			Module: "preddata_ok",
			Decls: []spec.Decl{
				wrapDecl,
				needDataDecl,
				&spec.RefrainDecl{
					Name: "ok_bool",
					Ret:  namedT("Unit"),
					Body: []spec.Stmt{
						&spec.BindStmt{Pattern: &spec.VarPat{Name: "_"}, Value: callT("need_data", []spec.StaticArgAST{argT(namedT("RecTree", argT(namedT("Bool"))))}), Span: sp(2)},
						&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(2)}, Span: sp(2)},
					},
					Span: sp(2),
				},
			},
		}
		assertAdmit(t, fOKData, prof)

		fBadData := &spec.File{
			Module: "preddata_cache",
			Decls: []spec.Decl{
				wrapDecl,
				needDataDecl,
				&spec.RefrainDecl{
					Name: "ok_then_bad",
					Ret:  namedT("Unit"),
					Body: []spec.Stmt{
						&spec.BindStmt{Pattern: &spec.VarPat{Name: "_"}, Value: callT("need_data", []spec.StaticArgAST{argT(namedT("RecTree", argT(namedT("Bool"))))}), Span: sp(2)},
						&spec.BindStmt{Pattern: &spec.VarPat{Name: "_"}, Value: callT("need_data", []spec.StaticArgAST{argT(namedT("RecTree", argT(namedT("Ticket"))))}), Span: sp(3)},
						&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
					},
					Span: sp(3),
				},
			},
		}
		assertReject(t, fBadData, prof, spec.ErrKind)
	})

	// 4. repeat/break joins ExitBreak.Live & pc and checks outer resource invariance on break.
	t.Run("4_repeat_break_pc_and_linearity", func(t *testing.T) {
		fBreakPC := &spec.File{
			Module: "repeat_break_pc",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "leak_break_pc",
				Args:    []spec.FieldAST{{Name: "s", Type: secBoolAST}},
				Ret:     namedT("Bool"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "fail", Index: "ExpectFailed"}}},
				Body: []spec.Stmt{
					&spec.RepeatStmt{
						Count: &spec.NatAST{Op: "const", Value: "1", Span: sp(2)},
						Body: []spec.Stmt{
							&spec.ExpectStmt{Cond: ident("s"), Span: sp(3)},
							&spec.BreakStmt{Span: sp(4)},
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(5)}, Span: sp(5)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fBreakPC, prof, spec.ErrFlow)

		// Breaking after consuming an outer linear resource in count=3 loop -> F4-USE.
		fBreakLin := &spec.File{
			Module: "repeat_break_lin",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "consume_in_break",
				Args:    []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
				Body: []spec.Stmt{
					&spec.RepeatStmt{
						Count: &spec.NatAST{Op: "const", Value: "3", Span: sp(2)},
						Body: []spec.Stmt{
							&spec.ExprStmt{Expr: call("await", ident("t")), Span: sp(3)},
							&spec.BreakStmt{Span: sp(4)},
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(5)}, Span: sp(5)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fBreakLin, prof, spec.ErrUse)
	})

	// 5. scope statement propagates pc, unreachable, observedEff, and consumed.
	t.Run("5_scope_propagates_pc_consumed_unreachable_eff", func(t *testing.T) {
		// expect s inside scope S taints outer pc -> subsequent `return true` must fail F4-FLOW!
		fScopePC := &spec.File{
			Module: "scope_pc",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "leak_scope_pc",
				Args:    []spec.FieldAST{{Name: "s", Type: secBoolAST}},
				Ret:     namedT("Bool"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "fail", Index: "ExpectFailed"}}},
				Body: []spec.Stmt{
					&spec.ScopeStmt{
						ScopeVar: "S",
						Body:     []spec.Stmt{&spec.ExpectStmt{Cond: ident("s"), Span: sp(2)}},
						Span:     sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fScopePC, prof, spec.ErrFlow)

		// Consuming linear ticket inside scope then again outside -> F4-USE!
		fScopeUse := &spec.File{
			Module: "scope_use",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "double_use_scope",
				Args:    []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
				Body: []spec.Stmt{
					&spec.ScopeStmt{
						ScopeVar: "S",
						Body:     []spec.Stmt{&spec.ExprStmt{Expr: call("await", ident("t")), Span: sp(2)}},
						Span:     sp(2),
					},
					&spec.ExprStmt{Expr: call("await", ident("t")), Span: sp(3)},
					&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fScopeUse, prof, spec.ErrUse)
	})

	// 6. match expression propagates acc.pc back on surviving arm after early return.
	t.Run("6_match_expr_propagates_pc_F4_FLOW", func(t *testing.T) {
		fMatchPC := &spec.File{
			Module: "match_pc_leak",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_match",
				Args: []spec.FieldAST{{Name: "s", Type: secBoolAST}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.BindStmt{
						Pattern: &spec.VarPat{Name: "_"},
						Value: &spec.MatchExpr{
							Scrutinees: []spec.Expr{ident("s")},
							Arms: []spec.MatchArm{
								{
									Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
									Stmts:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
									Span:     sp(2),
								},
								{
									Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: false, Span: sp(3)}, Span: sp(3)}},
									Body:     &spec.UnitLitExpr{Span: sp(3)},
									Span:     sp(3),
								},
							},
							Span: sp(2),
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(4)}, Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fMatchPC, prof, spec.ErrFlow)
	})

	// 7. open expression/stmt freshens x.Static (confusing two opens with same static name K) & open expr propagates exits/discharge.
	t.Run("7_open_freshen_static_and_open_expr_exits", func(t *testing.T) {
		exRet := &spec.ExistsTypeExpr{
			Binder: binder("N", "Nat"),
			Body:   namedT("Vec", argT(namedT("Bool")), argNVar("N")),
			Span:   sp(1),
		}
		fShadowSk := &spec.File{
			Module: "open_shadow_sk",
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Name: "same_name_collision",
					Args: []spec.FieldAST{
						{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))},
						{Name: "ys", Type: namedT("Window", argT(namedT("Bool")), argN("16"))},
					},
					Ret: exRet,
					Body: []spec.Stmt{
						&spec.OpenStmt{
							Target:  call("freeze", ident("xs")),
							Static:  "K",
							Binding: "vx",
							Body: []spec.Stmt{
								&spec.OpenStmt{
									Target:  call("freeze", ident("ys")),
									Static:  "K",
									Binding: "vy",
									Body: []spec.Stmt{
										// Tries to pack vx (length K$1) under inner witness K (which resolves to K$2)!
										&spec.ReturnStmt{Value: &spec.PackExpr{
											Witness: argNVar("K"),
											Value:   ident("vx"),
											Span:    sp(4),
										}, Span: sp(4)},
									},
									Span: sp(3),
								},
							},
							Span: sp(2),
						},
					},
					Span: sp(1),
				},
			},
		}
		assertReject(t, fShadowSk, prof, spec.ErrBound)

		// OpenExpr leaking linear binding via early return inside OpenExpr body -> F4-USE.
		exTicket := &spec.ExistsTypeExpr{
			Binder: binder("P", "Scope"),
			Body:   namedT("Ticket"),
			Span:   sp(1),
		}
		_ = unitTy
		fOpenExprLeak := &spec.File{
			Module: "open_expr_exit2",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_open_expr",
				Args: []spec.FieldAST{{Name: "ex", Type: exTicket}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.BindStmt{
						Pattern: &spec.VarPat{Name: "_"},
						Value: &spec.OpenExpr{
							Target:  ident("ex"),
							Static:  "P",
							Binding: "tk",
							Body: &spec.MatchExpr{
								Scrutinees: []spec.Expr{&spec.BoolLitExpr{Value: true, Span: sp(2)}},
								Arms: []spec.MatchArm{
									{
										Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
										Stmts:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
										Span:     sp(2),
									},
									{
										Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
										Stmts:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
										Span:     sp(2),
									},
								},
								Span: sp(2),
							},
							Span: sp(2),
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fOpenExprLeak, prof, spec.ErrUse)

		// OpenStmt & OpenExpr PC propagation parity with recheckOpen:
		// (a) opening @alice existential followed by public return -> F4-FLOW in Check;
		// (b) opening public existential with secret early return followed by public return -> F4-FLOW in Check;
		// (c) nearby positive baseline returning @alice Bool -> admitted by both Check & Recheck.
		exUnit := &spec.ExistsTypeExpr{
			Binder: binder("T", "Data"),
			Body:   namedT("Unit"),
			Span:   sp(1),
		}
		secExUnit := &spec.LabeledTypeExpr{
			Inner: exUnit,
			Label: spec.LabelAST{Readers: []string{"alice"}},
		}
		fOpenStmtSec := &spec.File{
			Module: "open_stmt_sec_pc",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_open_stmt_sec",
				Args: []spec.FieldAST{{Name: "ex", Type: secExUnit}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.OpenStmt{
						Target:  ident("ex"),
						Static:  "T",
						Binding: "u",
						Body:    []spec.Stmt{&spec.ExprStmt{Expr: &spec.UnitLitExpr{Span: sp(2)}, Span: sp(2)}},
						Span:    sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fOpenStmtSec, prof, spec.ErrFlow)

		fOpenStmtInnerRet := &spec.File{
			Module: "open_stmt_inner_ret_pc",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_open_stmt_inner",
				Args: []spec.FieldAST{
					{Name: "ex", Type: exUnit},
					{Name: "s", Type: secBoolAST},
				},
				Ret: namedT("Bool"),
				Body: []spec.Stmt{
					&spec.OpenStmt{
						Target:  ident("ex"),
						Static:  "T",
						Binding: "u",
						Body: []spec.Stmt{
							&spec.IfStmt{
								Cond: ident("s"),
								Then: []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
								Span: sp(2),
							},
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fOpenStmtInnerRet, prof, spec.ErrFlow)

		fOpenExprSec := &spec.File{
			Module: "open_expr_sec_pc",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_open_expr_sec",
				Args: []spec.FieldAST{{Name: "ex", Type: secExUnit}},
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{
					&spec.BindStmt{
						Pattern: &spec.VarPat{Name: "_"},
						Value: &spec.OpenExpr{
							Target:  ident("ex"),
							Static:  "T",
							Binding: "u",
							Body:    &spec.UnitLitExpr{Span: sp(2)},
							Span:    sp(2),
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fOpenExprSec, prof, spec.ErrFlow)

		fOpenExprInnerRet := &spec.File{
			Module: "open_expr_inner_ret_pc",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_open_expr_inner",
				Args: []spec.FieldAST{
					{Name: "ex", Type: exUnit},
					{Name: "s", Type: secBoolAST},
				},
				Ret: namedT("Bool"),
				Body: []spec.Stmt{
					&spec.BindStmt{
						Pattern: &spec.VarPat{Name: "_"},
						Value: &spec.OpenExpr{
							Target:  ident("ex"),
							Static:  "T",
							Binding: "u",
							Body: &spec.MatchExpr{
								Scrutinees: []spec.Expr{ident("s")},
								Arms: []spec.MatchArm{
									{
										Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
										Stmts:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
										Span:     sp(2),
									},
									{
										Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}},
										Body:     &spec.UnitLitExpr{Span: sp(2)},
										Span:     sp(2),
									},
								},
								Span: sp(2),
							},
							Span: sp(2),
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fOpenExprInnerRet, prof, spec.ErrFlow)

		// Positive baseline: opening @alice existential and returning @alice Bool passes BOTH Check & Recheck!
		fOpenSecOK := &spec.File{
			Module: "open_sec_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "ok_open_sec",
				Args: []spec.FieldAST{{Name: "ex", Type: secExUnit}},
				Ret:  secBoolAST,
				Body: []spec.Stmt{
					&spec.OpenStmt{
						Target:  ident("ex"),
						Static:  "T",
						Binding: "u",
						Body:    []spec.Stmt{&spec.ExprStmt{Expr: &spec.UnitLitExpr{Span: sp(2)}, Span: sp(2)}},
						Span:    sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(3)}, Span: sp(3)},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fOpenSecOK, prof)
	})

	// 8. Composite literals (tuple, record, ctor, positional record) stage moved linear temps
	//    with fresh origins so failing later args catch leaks AND duplicate uses like (t, t) fail in Check!
	t.Run("8_composite_literal_linear_staging_on_fail_F4_USE", func(t *testing.T) {
		pairRec := &spec.RecordDecl{
			Name:   "LinPair",
			Fields: []spec.FieldAST{{Name: "a", Type: namedT("Ticket")}, {Name: "b", Type: namedT("Bool")}},
			Span:   sp(1),
		}
		pairChoice := &spec.ChoiceDecl{
			Name:     "LinChoice",
			Variants: []spec.VariantAST{{Name: "MkPair", Payload: []spec.PayloadAST{{Type: namedT("Ticket"), Span: sp(1)}, {Type: namedT("Bool"), Span: sp(1)}}, Span: sp(1)}},
			Span:     sp(1),
		}
		pair2Rec := &spec.RecordDecl{
			Name:   "LinPair2",
			Fields: []spec.FieldAST{{Name: "a", Type: namedT("Ticket")}, {Name: "b", Type: namedT("Ticket")}},
			Span:   sp(1),
		}
		pair2Choice := &spec.ChoiceDecl{
			Name:     "LinChoice2",
			Variants: []spec.VariantAST{{Name: "MkPair2", Payload: []spec.PayloadAST{{Type: namedT("Ticket"), Span: sp(1)}, {Type: namedT("Ticket"), Span: sp(1)}}, Span: sp(1)}},
			Span:     sp(1),
		}
		tryFailExpr := &spec.UnaryExpr{Op: "try", Expr: ident("res"), Span: sp(2)}

		// Normal path returns lit directly so ONLY the FailExit from `try res` leaks the staged linear temp!
		checkFailCase := func(name string, decls []spec.Decl, retTy spec.TypeExpr, lit spec.Expr) {
			t.Helper()
			f := &spec.File{
				Module: "stage_" + name,
				Decls: append(decls, &spec.RefrainDecl{
					Name: "bad_" + name,
					Args: []spec.FieldAST{
						{Name: "t", Type: namedT("Ticket")},
						{Name: "res", Type: namedT("Result", argT(namedT("Bool")), argT(namedT("Bool")))},
					},
					Ret:     retTy,
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "fail"}}},
					Body: []spec.Stmt{
						&spec.ReturnStmt{Value: lit, Span: sp(2)},
					},
					Span: sp(1),
				}),
			}
			assertReject(t, f, prof, spec.ErrUse)
		}

		tupTy := &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("Ticket"), namedT("Bool")}, Span: sp(1)}
		checkFailCase("tuple", nil, tupTy, &spec.TupleExpr{Elems: []spec.Expr{ident("t"), tryFailExpr}, Span: sp(2)})
		checkFailCase("record", []spec.Decl{pairRec}, namedT("LinPair"), &spec.RecordExpr{
			TypeName: "LinPair",
			Fields: []spec.RecordFieldInit{
				{Name: "a", Value: ident("t"), Span: sp(2)},
				{Name: "b", Value: tryFailExpr, Span: sp(2)},
			},
			Span: sp(2),
		})
		checkFailCase("ctor", []spec.Decl{pairChoice}, namedT("LinChoice"), call("MkPair", ident("t"), tryFailExpr))
		checkFailCase("pos_record", []spec.Decl{pairRec}, namedT("LinPair"), call("LinPair", ident("t"), tryFailExpr))

		// Staging must use a fresh temp origin so double-moving `t` in the same literal fails F4-USE in Check!
		checkDupCase := func(name string, decls []spec.Decl, retTy spec.TypeExpr, lit spec.Expr) {
			t.Helper()
			f := &spec.File{
				Module: "dup_" + name,
				Decls: append(decls, &spec.RefrainDecl{
					Name: "dup_" + name,
					Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
					Ret:  retTy,
					Body: []spec.Stmt{
						&spec.ReturnStmt{Value: lit, Span: sp(2)},
					},
					Span: sp(1),
				}),
			}
			assertReject(t, f, prof, spec.ErrUse)
		}
		tup2Ty := &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("Ticket"), namedT("Ticket")}, Span: sp(1)}
		checkDupCase("tuple", nil, tup2Ty, &spec.TupleExpr{Elems: []spec.Expr{ident("t"), ident("t")}, Span: sp(2)})
		checkDupCase("record", []spec.Decl{pair2Rec}, namedT("LinPair2"), &spec.RecordExpr{
			TypeName: "LinPair2",
			Fields: []spec.RecordFieldInit{
				{Name: "a", Value: ident("t"), Span: sp(2)},
				{Name: "b", Value: ident("t"), Span: sp(2)},
			},
			Span: sp(2),
		})
		checkDupCase("ctor", []spec.Decl{pair2Choice}, namedT("LinChoice2"), call("MkPair2", ident("t"), ident("t")))
		checkDupCase("pos_record", []spec.Decl{pair2Rec}, namedT("LinPair2"), call("LinPair2", ident("t"), ident("t")))

		// Nearby positive baseline: single move in tuple returned cleanly -> admitted by Check & Recheck!
		fTupleOK := &spec.File{
			Module: "stage_tuple_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "ok_tuple",
				Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
				Ret:  tupTy,
				Body: []spec.Stmt{
					&spec.ReturnStmt{Value: &spec.TupleExpr{Elems: []spec.Expr{ident("t"), &spec.BoolLitExpr{Value: true, Span: sp(2)}}, Span: sp(2)}, Span: sp(2)},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fTupleOK, prof)
	})
}

func TestPhase1a2IFCRecheckSessionsSoundness(t *testing.T) {
	prof := spec.DefaultProfile()
	deps := testDeps()

	// 1. mergeControlSummaries & publish union incomparable RequiredSink sets.
	t.Run("1_incomparable_sinks_unioned", func(t *testing.T) {
		a := spec.ControlSummary{CaptureLabel: spec.PublicLabel(), HasLatentSink: true, RequiredSink: spec.SetLabel("alice")}
		b := spec.ControlSummary{CaptureLabel: spec.PublicLabel(), HasLatentSink: true, RequiredSink: spec.SetLabel("bob")}
		m := mergeControlSummaries(a, b)
		if !m.HasLatentSink || !m.RequiredSink.Equal(spec.SetLabel("alice", "bob")) {
			t.Fatalf("expected RequiredSink={alice,bob}, got %+v", m)
		}

		// Refrain publishing to alice AND bob requires pc to cover {alice,bob}.
		aliceLbl := spec.LabelAST{Readers: []string{"alice"}}
		bobLbl := spec.LabelAST{Readers: []string{"bob"}}
		abLbl := spec.LabelAST{Readers: []string{"alice", "bob"}}
		mkTwoSinkFile := func(condLbl spec.LabelAST) *spec.File {
			return &spec.File{
				Module: "two_sinks",
				Decls: []spec.Decl{
					&spec.RefrainDecl{
						Name: "sink_ab",
						Params: []spec.BinderAST{
							binder("S", "Scope"),
						},
						Args: []spec.FieldAST{
							{Name: "pa", Type: namedT("SendPermit", argRaw("S"), argRaw("alice"))},
							{Name: "pb", Type: namedT("SendPermit", argRaw("S"), argRaw("bob"))},
						},
						Ret:     namedT("Unit"),
						Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "publish", Index: "S"}}},
						Body: []spec.Stmt{
							&spec.ExprStmt{Expr: call("publish", ident("pa"), &spec.BoolLitExpr{Value: true, Span: sp(2)}), Span: sp(2)},
							&spec.ExprStmt{Expr: call("publish", ident("pb"), &spec.BoolLitExpr{Value: false, Span: sp(3)}), Span: sp(3)},
						},
						Span: sp(1),
					},
					&spec.RefrainDecl{
						Name: "caller",
						Params: []spec.BinderAST{
							binder("S", "Scope"),
						},
						Args: []spec.FieldAST{
							{Name: "cond", Type: &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: condLbl}},
							{Name: "pa", Type: namedT("SendPermit", argRaw("S"), argRaw("alice"))},
							{Name: "pb", Type: namedT("SendPermit", argRaw("S"), argRaw("bob"))},
						},
						Ret:     namedT("Unit"),
						Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "publish", Index: "S"}}},
						Body: []spec.Stmt{
							&spec.IfStmt{
								Cond: ident("cond"),
								Then: []spec.Stmt{&spec.ExprStmt{Expr: call("sink_ab", ident("pa"), ident("pb")), Span: sp(5)}},
								Span: sp(4),
							},
						},
						Span: sp(4),
					},
				},
			}
		}
		// Secret {alice} branch calling {alice,bob} sink leaks to bob -> F4-FLOW!
		assertReject(t, mkTwoSinkFile(aliceLbl), prof, spec.ErrFlow)
		// Secret {bob} branch calling {alice,bob} sink leaks to alice -> F4-FLOW!
		assertReject(t, mkTwoSinkFile(bobLbl), prof, spec.ErrFlow)
		// Nearest positive: {alice,bob} branch covers both audiences -> admitted by Check & Recheck!
		assertAdmit(t, mkTwoSinkFile(abLbl), prof)
	})

	// 2. Declaration-order-independent refrainControl (forward call to latent sink) + Recheck parity.
	t.Run("2_forward_refrain_control_F4_FLOW", func(t *testing.T) {
		secBool := &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: spec.LabelAST{Readers: []string{"alice"}}}
		mkForward := func(condTy spec.TypeExpr) *spec.File {
			return &spec.File{
				Module: "fwd_ctrl",
				Decls: []spec.Decl{
					// Caller declared BEFORE callee!
					&spec.RefrainDecl{
						Name:    "caller_first",
						Args:    []spec.FieldAST{{Name: "flag", Type: condTy}},
						Ret:     namedT("Unit"),
						Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "play"}}},
						Body: []spec.Stmt{
							&spec.IfStmt{
								Cond: ident("flag"),
								Then: []spec.Stmt{&spec.ExprStmt{Expr: call("beep_later"), Span: sp(2)}},
								Span: sp(2),
							},
						},
						Span: sp(1),
					},
					&spec.RefrainDecl{
						Name:    "beep_later",
						Ret:     namedT("Unit"),
						Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "play"}}},
						Body: []spec.Stmt{
							&spec.ExprStmt{Expr: call("play_cue", intLit("1", "")), Span: sp(4)},
						},
						Span: sp(3),
					},
				},
			}
		}
		assertReject(t, mkForward(secBool), prof, spec.ErrFlow)
		assertAdmit(t, mkForward(namedT("Bool")), prof)
	})

	// 3. release checks ctx.pc and ContainsCredential (including zero-arg nominal wrappers).
	t.Run("3_release_pc_and_nominal_credential_F4_FLOW", func(t *testing.T) {
		secBool := &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: spec.LabelAST{Readers: []string{"alice"}}}
		// (a) release under secret pc -> F4-FLOW.
		fSecretPC := &spec.File{
			Module: "rel_pc",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:   "bad_rel_pc",
				Params: []spec.BinderAST{binder("S", "Scope")},
				Args: []spec.FieldAST{
					{Name: "s", Type: secBool},
					{Name: "pm", Type: namedT("ReleasePermit", argRaw("S"), argRaw("Public"))},
					{Name: "v", Type: secBool},
				},
				Ret:     namedT("Bool"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "release", Index: "S"}}},
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: ident("s"),
						Then: []spec.Stmt{&spec.ReturnStmt{Value: call("release", ident("pm"), ident("v")), Span: sp(3)}},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: false, Span: sp(4)}, Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fSecretPC, prof, spec.ErrFlow)

		// (b) release of zero-arg nominal wrapper containing Credential -> F4-FLOW.
		fCredBox := &spec.File{
			Module: "rel_cred_box",
			Decls: []spec.Decl{
				&spec.RecordDecl{
					Name:   "CredBox",
					Fields: []spec.FieldAST{{Name: "c", Type: namedT("Credential")}},
					Span:   sp(1),
				},
				&spec.RefrainDecl{
					Name:   "bad_rel_cred",
					Params: []spec.BinderAST{binder("S", "Scope")},
					Args: []spec.FieldAST{
						{Name: "pm", Type: namedT("ReleasePermit", argRaw("S"), argRaw("Public"))},
						{Name: "box", Type: &spec.LabeledTypeExpr{Inner: namedT("CredBox"), Label: spec.LabelAST{Readers: []string{"alice"}}}},
					},
					Ret:     namedT("CredBox"),
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "release", Index: "S"}}},
					Body: []spec.Stmt{
						&spec.ReturnStmt{Value: call("release", ident("pm"), ident("box")), Span: sp(3)},
					},
					Span: sp(2),
				},
			},
		}
		assertReject(t, fCredBox, prof, spec.ErrFlow)

		// Nearest positive: release non-credential under Public pc -> admitted by Check & Recheck!
		fRelOK := &spec.File{
			Module: "rel_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:   "ok_rel",
				Params: []spec.BinderAST{binder("S", "Scope")},
				Args: []spec.FieldAST{
					{Name: "pm", Type: namedT("ReleasePermit", argRaw("S"), argRaw("Public"))},
					{Name: "v", Type: secBool},
				},
				Ret:     namedT("Bool"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "release", Index: "S"}}},
				Body: []spec.Stmt{
					&spec.ReturnStmt{Value: call("release", ident("pm"), ident("v")), Span: sp(2)},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fRelOK, prof)
	})

	// 4. payloadSymbolBounds rejects unbounded symbolic NatExpr and TBytes High*2 uint64 overflow.
	t.Run("4_payloadSymbolBounds_symbolic_and_overflow_F4_SIZE", func(t *testing.T) {
		mkSymFrame := func(where []spec.PredicateAST) *spec.File {
			return &spec.File{
				Module: "sym_frame",
				Decls: []spec.Decl{&spec.RefrainDecl{
					Name: "send_sym",
					Params: []spec.BinderAST{
						binder("N", "Nat"),
					},
					Where: where,
					Args: []spec.FieldAST{
						{Name: "xs", Type: namedT("Seq", argT(namedT("Glyph", argN("16"))), argN("1"), argNVar("N"))},
					},
					Ret:     namedT("Unit"),
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "send"}}},
					Body: []spec.Stmt{
						&spec.FrameStmt{Sender: "a", Kind: "say", Payload: ident("xs"), Span: sp(2)},
					},
					Span: sp(1),
				}},
			}
		}
		// Unbounded symbolic N -> F4-SIZE (never silently 0!).
		assertReject(t, mkSymFrame(nil), prof, spec.ErrSize)
		// Proven N <= 4096 -> admitted by Check & Recheck!
		assertAdmit(t, mkSymFrame([]spec.PredicateAST{
			{Op: "<=", Left: &spec.NatAST{Op: "var", Value: "N", Span: sp(1)}, Right: &spec.NatAST{Op: "const", Value: "4096", Span: sp(1)}, Span: sp(1)},
		}), prof)

		// TBytes High = 9223372036854775808 (2^63): High*2 would wrap uint64 to 0!
		fOverflow := &spec.File{
			Module: "bytes_overflow_frame",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "send_huge_bytes",
				Args: []spec.FieldAST{
					{Name: "bs", Type: namedT("Bytes", argN("1"), argN("9223372036854775808"))},
				},
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "send"}}},
				Body: []spec.Stmt{
					&spec.FrameStmt{Sender: "a", Kind: "say", Payload: ident("bs"), Span: sp(2)},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fOverflow, prof, spec.ErrSize)
	})

	// 5. Callee cost charged (order-independently) & repeat branching multiplies by N.
	t.Run("5_callee_cost_and_repeat_branching_F4_BUDGET", func(t *testing.T) {
		fCallee := &spec.File{
			Module: "callee_cost",
			Decls: []spec.Decl{
				// Caller declared BEFORE heavy callee!
				&spec.RefrainDecl{
					Name: "caller",
					Ret:  namedT("Unit"),
					Body: []spec.Stmt{
						&spec.RepeatStmt{
							Count: &spec.NatAST{Op: "const", Value: "100", Span: sp(2)},
							Body:  []spec.Stmt{&spec.ExprStmt{Expr: call("heavy"), Span: sp(2)}},
							Span:  sp(2),
						},
					},
					Span: sp(1),
				},
				&spec.RefrainDecl{
					Name: "heavy",
					Ret:  namedT("Unit"),
					Body: []spec.Stmt{
						&spec.RepeatStmt{
							Count: &spec.NatAST{Op: "const", Value: "100", Span: sp(4)},
							Body:  []spec.Stmt{&spec.BindStmt{Pattern: &spec.WildPat{Span: sp(4)}, Value: call("len", &spec.ListExpr{Elems: []spec.Expr{&spec.BoolLitExpr{Value: true}}, Span: sp(4)}), Span: sp(4)}},
							Span:  sp(4),
						},
					},
					Span: sp(3),
				},
			},
		}
		// Real cost.Analyzer.CheckAdmission enforces MaxExpandedSteps; wrap fakeCost to mirror it in standalone core tests.
		stepDeps := testDeps()
		stepDeps.Cost = &stepBudgetCost{fakeCost: &fakeCost{}}
		tight := prof
		tight.MaxExpandedSteps = 5000
		if _, d := Check(fCallee, stepDeps, tight); !d.HasCode(spec.ErrBudget) {
			t.Fatalf("expected F4-BUDGET when caller invokes heavy callee 100x (10000 > 5000), got: %s", d.Error())
		}
		loose := prof
		loose.MaxExpandedSteps = 20000
		mod, diags := Check(fCallee, stepDeps, loose)
		if diags.HasErrors() {
			t.Fatalf("expected callee cost admit under cap 20000, got: %s", diags.Error())
		}
		if st := mod.Refrains[0].Cost.Cumulative["steps"]; st == nil || st.Int64() < 10000 {
			t.Fatalf("expected caller Cost.Cumulative[steps] >= 10000 (100 * heavy), got %v", st)
		}
		if rd := Recheck(mod, stepDeps, loose); rd.HasErrors() {
			t.Fatalf("expected Recheck to admit caller with propagated callee cost, got: %s", rd.Error())
		}
		// Tampering caller's steps to 0 must fail Recheck with F4-PROOF!
		mod.Refrains[0].Cost.Cumulative["steps"] = big.NewInt(0)
		if rd := Recheck(mod, stepDeps, loose); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF when caller understates callee cost in Recheck, got: %s", rd.Error())
		}

		// Repeat branching: repeat 3 { rec(false) } at depth 3 -> Branching=3, W(3)=40 (not 4!).
		fRepBranch := &spec.File{
			Module: "rep_branch",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:  "rec",
				Args:  []spec.FieldAST{{Name: "b", Type: namedT("Bool")}},
				Ret:   namedT("Unit"),
				Depth: &spec.NatAST{Op: "const", Value: "3", Span: sp(1)},
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: ident("b"),
						Then: []spec.Stmt{
							&spec.RepeatStmt{
								Count: &spec.NatAST{Op: "const", Value: "3", Span: sp(3)},
								Body:  []spec.Stmt{&spec.ExprStmt{Expr: call("rec", &spec.BoolLitExpr{Value: false, Span: sp(3)}), Span: sp(3)}},
								Span:  sp(3),
							},
						},
						Span: sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		cap39 := prof
		cap39.MaxExpandedSteps = 39
		assertReject(t, fRepBranch, cap39, spec.ErrBudget)
		cap40 := prof
		cap40.MaxExpandedSteps = 40
		modRep := assertAdmit(t, fRepBranch, cap40)
		if modRep.Refrains[0].Branching != 3 {
			t.Fatalf("expected repeat-3 self-call Branching=3, got %d", modRep.Refrains[0].Branching)
		}
	})

	// 8a. unify compares previously ignored discriminant fields on TRef/TAnswer/TTail/TEndpoint/TRound/TReply/TPermit.
	t.Run("8a_unify_discriminant_fields", func(t *testing.T) {
		chk := newChecker(&spec.File{Module: "u"}, deps, prof)
		defer chk.releaseAux()
		k := newStaticEnv(nil)
		unit := &spec.TPrim{Kind: spec.PrimUnit}
		cases := []struct {
			name string
			a, b spec.Type
		}{
			{"TRef_sender", &spec.TRef{Circuit: "C", Sender: "a", Kind: "say", Low: spec.NatConst(1), High: spec.NatConst(1)}, &spec.TRef{Circuit: "C", Sender: "b", Kind: "say", Low: spec.NatConst(1), High: spec.NatConst(1)}},
			{"TRef_kind", &spec.TRef{Circuit: "C", Sender: "a", Kind: "say", Low: spec.NatConst(1), High: spec.NatConst(1)}, &spec.TRef{Circuit: "C", Sender: "a", Kind: "which", Low: spec.NatConst(1), High: spec.NatConst(1)}},
			{"TRef_bounds", &spec.TRef{Circuit: "C", Low: spec.NatConst(1), High: spec.NatConst(2)}, &spec.TRef{Circuit: "C", Low: spec.NatConst(1), High: spec.NatConst(10)}},
			{"TAnswer_peer", &spec.TAnswer{Circuit: "C", FrameID: "q1", Peer: "a"}, &spec.TAnswer{Circuit: "C", FrameID: "q1", Peer: "b"}},
			{"TTail_sender", &spec.TTail{Circuit: "C", Sender: "a", FrameID: "p1", AccLen: spec.NatConst(2)}, &spec.TTail{Circuit: "C", Sender: "b", FrameID: "p1", AccLen: spec.NatConst(2)}},
			{"TTail_frame", &spec.TTail{Circuit: "C", Sender: "a", FrameID: "p1", AccLen: spec.NatConst(2)}, &spec.TTail{Circuit: "C", Sender: "a", FrameID: "p2", AccLen: spec.NatConst(2)}},
			{"TEndpoint_role", &spec.TEndpoint{Circuit: "C", Protocol: "P", Role: "caller", State: "Idle"}, &spec.TEndpoint{Circuit: "C", Protocol: "P", Role: "worker", State: "Idle"}},
			{"TRound_id", &spec.TRound{Mesh: "M", ID: "r1", From: "c", Pool: "w", N: spec.NatConst(2), Payload: unit}, &spec.TRound{Mesh: "M", ID: "r2", From: "c", Pool: "w", N: spec.NatConst(2), Payload: unit}},
			{"TRound_pool", &spec.TRound{Mesh: "M", ID: "r1", From: "c", Pool: "w1", N: spec.NatConst(2), Payload: unit}, &spec.TRound{Mesh: "M", ID: "r1", From: "c", Pool: "w2", N: spec.NatConst(2), Payload: unit}},
			{"TReply_from", &spec.TReply{Mesh: "M", ID: "r1", From: "w1", To: "c", Payload: unit}, &spec.TReply{Mesh: "M", ID: "r1", From: "w2", To: "c", Payload: unit}},
			{"TPermit_reusable", &spec.TPermit{Kind: "SendPermit", Scope: "S", Reusable: true, Audience: spec.PublicLabel()}, &spec.TPermit{Kind: "SendPermit", Scope: "S", Reusable: false, Audience: spec.PublicLabel()}},
		}
		for _, tc := range cases {
			if d := chk.unify(tc.a, tc.b, k, nil, sp(1)); d == nil {
				t.Fatalf("%s: expected unify(%s, %s) to fail, got nil", tc.name, tc.a, tc.b)
			}
		}
	})

	// 8b. Cyclic nominal record/choice definitions rejected; well-founded recursive choices admitted.
	t.Run("8b_cyclic_nominal_defs_F4_TYPE", func(t *testing.T) {
		fSelfRec := &spec.File{
			Module: "cyc_rec",
			Decls: []spec.Decl{
				&spec.RecordDecl{Name: "Loop", Fields: []spec.FieldAST{{Name: "next", Type: namedT("Loop")}}, Span: sp(1)},
			},
		}
		assertReject(t, fSelfRec, prof, spec.ErrType)

		fMutRec := &spec.File{
			Module: "cyc_mut",
			Decls: []spec.Decl{
				&spec.RecordDecl{Name: "A", Fields: []spec.FieldAST{{Name: "b", Type: namedT("B")}}, Span: sp(1)},
				&spec.RecordDecl{Name: "B", Fields: []spec.FieldAST{{Name: "a", Type: namedT("A")}}, Span: sp(2)},
			},
		}
		assertReject(t, fMutRec, prof, spec.ErrType)

		fUninhabChoice := &spec.File{
			Module: "cyc_choice",
			Decls: []spec.Decl{
				&spec.ChoiceDecl{
					Name:     "Infinite",
					Variants: []spec.VariantAST{{Name: "Wrap", Payload: []spec.PayloadAST{{Type: namedT("Infinite"), Span: sp(2)}}, Span: sp(2)}},
					Span:     sp(1),
				},
			},
		}
		assertReject(t, fUninhabChoice, prof, spec.ErrType)

		// Well-founded Option-guarded record & base-case choice pass cleanly.
		fWellFounded := &spec.File{
			Module: "well_founded",
			Decls: []spec.Decl{
				&spec.RecordDecl{Name: "OptNode", Fields: []spec.FieldAST{{Name: "next", Type: namedT("Option", argT(namedT("OptNode")))}}, Span: sp(1)},
				&spec.ChoiceDecl{
					Name: "Tree",
					Variants: []spec.VariantAST{
						{Name: "Leaf", Payload: []spec.PayloadAST{{Type: namedT("Bool"), Span: sp(2)}}, Span: sp(2)},
						{Name: "Branch", Payload: []spec.PayloadAST{{Type: namedT("Tree"), Span: sp(3)}, {Type: namedT("Tree"), Span: sp(3)}}, Span: sp(3)},
					},
					Span: sp(2),
				},
			},
		}
		assertAdmit(t, fWellFounded, prof)
	})

	// 8c. Scope smuggling inside containers & let-bound aliases rejected in Check & Recheck; local closure allowed.
	t.Run("8c_scope_smuggle_containers_and_local_closure", func(t *testing.T) {
		exScopeTy := &spec.ExistsTypeExpr{
			Binder: binder("S", "Scope"),
			Body:   namedT("Unit"),
			Span:   sp(1),
		}
		// Smuggling pack(s, ()) via let + Some(pkg) out of scope s -> F4-SCOPE!
		fSmuggle := &spec.File{
			Module: "smuggle_container",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "leak_pack",
				Ret:  namedT("Option", argT(exScopeTy)),
				Body: []spec.Stmt{
					&spec.ScopeStmt{
						ScopeVar: "s",
						Body: []spec.Stmt{
							&spec.BindStmt{
								Pattern: &spec.VarPat{Name: "pkg", Span: sp(3)},
								Type:    exScopeTy,
								Value:   &spec.PackExpr{Witness: argRaw("s"), Value: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
								Span:    sp(3),
							},
							&spec.ReturnStmt{Value: call("Some", ident("pkg")), Span: sp(4)},
						},
						Span: sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertReject(t, fSmuggle, prof, spec.ErrScope)

		// Purely local closure using scoped value inside scope s and returning Unit -> admitted!
		fLocalOK := &spec.File{
			Module: "local_closure_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "local_ok",
				Ret:  namedT("Unit"),
				Body: []spec.Stmt{
					&spec.ScopeStmt{
						ScopeVar: "s",
						Body: []spec.Stmt{
							&spec.BindStmt{
								Pattern: &spec.VarPat{Name: "f", Span: sp(3)},
								Value: &spec.ClosureExpr{
									Ret:  namedT("Unit"),
									Body: &spec.UnitLitExpr{Span: sp(3)},
									Span: sp(3),
								},
								Span: sp(3),
							},
							&spec.ExprStmt{Expr: call("f"), Span: sp(4)},
						},
						Span: sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fLocalOK, prof)
	})

	// 7. Check & Recheck CheckCoverage parity on exhaustive/non-exhaustive (Bool, Bool), Option<(Bool, Bool)>, and Fin<0>.
	t.Run("7_match_tuple_option_tuple_and_fin0_coverage_parity", func(t *testing.T) {
		realDeps := testDeps()
		realDeps.Bounds = bounds.NewProver()

		pairAST := &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("Bool"), namedT("Bool")}, Span: sp(1)}
		optPairAST := namedT("Option", argT(pairAST))
		bTrue := &spec.LitPat{Expr: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}
		bFalse := &spec.LitPat{Expr: &spec.BoolLitExpr{Value: false, Span: sp(2)}, Span: sp(2)}
		wild := &spec.WildPat{Span: sp(2)}
		uLit := &spec.UnitLitExpr{Span: sp(2)}

		checkAdmitReal := func(f *spec.File) {
			t.Helper()
			mod, diags := Check(f, realDeps, prof)
			if diags.HasErrors() {
				t.Fatalf("expected Check admit for %s, got: %s", f.Module, diags.Error())
			}
			if rd := Recheck(mod, realDeps, prof); rd.HasErrors() {
				t.Fatalf("expected Recheck admit for %s, got: %s", f.Module, rd.Error())
			}
		}
		checkRejectReal := func(f *spec.File, want spec.DiagCode) {
			t.Helper()
			if _, diags := Check(f, realDeps, prof); !diags.HasCode(want) {
				t.Fatalf("expected Check %s for %s, got: %s", want, f.Module, diags.Error())
			}
		}

		// (a) (Bool, Bool) exhaustive vs non-exhaustive without wildcard fallback.
		pairArms := []spec.MatchArm{
			{Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bTrue, wild}, Span: sp(2)}}, Body: uLit, Span: sp(2)},
			{Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bTrue}, Span: sp(3)}}, Body: uLit, Span: sp(3)},
			{Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bFalse}, Span: sp(4)}}, Body: uLit, Span: sp(4)},
		}
		mkPairFile := func(modName string, arms []spec.MatchArm) *spec.File {
			return &spec.File{
				Module: modName,
				Decls: []spec.Decl{&spec.RefrainDecl{
					Name: "match_pair",
					Args: []spec.FieldAST{{Name: "p", Type: pairAST}},
					Ret:  namedT("Unit"),
					Body: []spec.Stmt{&spec.ReturnStmt{
						Value: &spec.MatchExpr{Scrutinees: []spec.Expr{ident("p")}, Arms: arms, Span: sp(2)},
						Span:  sp(2),
					}},
					Span: sp(1),
				}},
			}
		}
		checkAdmitReal(mkPairFile("pair_exhaustive", pairArms))
		checkRejectReal(mkPairFile("pair_missing", pairArms[:2]), spec.ErrCover)

		// (b) Option<(Bool, Bool)> exhaustive vs non-exhaustive.
		optPairArms := []spec.MatchArm{
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bTrue, wild}, Span: sp(2)}}, Span: sp(2)}}, Body: uLit, Span: sp(2)},
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bTrue}, Span: sp(3)}}, Span: sp(3)}}, Body: uLit, Span: sp(3)},
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bFalse}, Span: sp(4)}}, Span: sp(4)}}, Body: uLit, Span: sp(4)},
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "None", Span: sp(5)}}, Body: uLit, Span: sp(5)},
		}
		mkOptPairFile := func(modName string, arms []spec.MatchArm) *spec.File {
			return &spec.File{
				Module: modName,
				Decls: []spec.Decl{&spec.RefrainDecl{
					Name: "match_opt_pair",
					Args: []spec.FieldAST{{Name: "op", Type: optPairAST}},
					Ret:  namedT("Unit"),
					Body: []spec.Stmt{&spec.ReturnStmt{
						Value: &spec.MatchExpr{Scrutinees: []spec.Expr{ident("op")}, Arms: arms, Span: sp(2)},
						Span:  sp(2),
					}},
					Span: sp(1),
				}},
			}
		}
		checkAdmitReal(mkOptPairFile("opt_pair_exhaustive", optPairArms))
		checkRejectReal(mkOptPairFile("opt_pair_missing", []spec.MatchArm{optPairArms[0], optPairArms[1], optPairArms[3]}), spec.ErrCover)

		// (c) Fin<0> closed empty domain [0, -1] in Check & Recheck.
		chk := newChecker(&spec.File{Module: "fin0_chk"}, realDeps, prof)
		defer chk.releaseAux()
		col := chk.buildCoverageColumn(&spec.TFin{N: spec.NatConst(0)}, newStaticEnv(nil), nil)
		if col.IsOpen || !col.HasRange || col.RangeLow.Sign() != 0 || col.RangeHigh.Cmp(big.NewInt(-1)) != 0 {
			t.Fatalf("expected Check buildCoverageColumn(Fin<0>) to return closed empty range [0, -1], got %+v", col)
		}
	})
}

type stepBudgetCost struct {
	*fakeCost
}

func (s *stepBudgetCost) CheckAdmission(cs spec.CostSummary, prof spec.Profile, span spec.Span) *spec.Diag {
	if prof.MaxExpandedSteps > 0 {
		if st := cs.Cumulative["steps"]; st != nil && st.Cmp(new(big.Int).SetUint64(prof.MaxExpandedSteps)) > 0 {
			return spec.NewDiag(spec.ErrBudget, span, "cumulative steps %s exceed cap %d", st, prof.MaxExpandedSteps)
		}
	}
	return s.fakeCost.CheckAdmission(cs, prof, span)
}

func TestPhase3a4UnifyHullDAGCycleAndWiredHooks(t *testing.T) {
	prof := spec.DefaultProfile()
	realDeps := testDeps()
	realDeps.Bounds = bounds.NewProver()
	realDeps.Cost = cost.NewAnalyzer()
	realDeps.Uses = uses.NewChecker()
	realDeps.Sessions = sessions.NewChecker()

	// 1. Indexed union-find + path compression + O(1) skolem-level escape & level lowering.
	t.Run("1_union_find_chain_and_o1_skolem_escape", func(t *testing.T) {
		c := newChecker(nil, realDeps, prof)
		defer c.releaseAux()
		k := newStaticEnv(nil)

		const chainLen = 2000
		metas := make([]*spec.TMeta, chainLen)
		for i := 0; i < chainLen; i++ {
			metas[i] = c.freshMeta(spec.Kind{Tag: spec.KindType})
		}
		for i := 0; i < chainLen-1; i++ {
			if d := c.unify(metas[i], metas[i+1], k, nil, sp(1)); d != nil {
				t.Fatalf("unify chain step %d failed: %v", i, d)
			}
		}
		if d := c.unify(metas[chainLen-1], &spec.TPrim{Kind: spec.PrimBool}, k, nil, sp(1)); d != nil {
			t.Fatalf("unify chain tail failed: %v", d)
		}
		for _, idx := range []int{0, chainLen / 2, chainLen - 1} {
			got := c.resolveType(metas[idx], k)
			if p, ok := got.(*spec.TPrim); !ok || p.Kind != spec.PrimBool {
				t.Fatalf("resolveType(metas[%d]) = %v, want Bool", idx, got)
			}
		}

		// O(1) skolem escape with 500 registered inner skolems and level lowering across meta-meta union.
		outer := c.freshMeta(spec.Kind{Tag: spec.KindType}) // level 0
		c.skolemDepth++
		inner := c.freshMeta(spec.Kind{Tag: spec.KindType}) // level 1
		var lastSk string
		for i := 0; i < 500; i++ {
			lastSk = c.freshSkolem(fmt.Sprintf("SK%d", i))
			c.registerSkolem(lastSk, c.skolemDepth)
		}
		// Unifying outer (level 0) with inner (level 1) lowers inner's root level to 0.
		if d := c.unify(outer, inner, k, nil, sp(2)); d != nil {
			t.Fatalf("unify(outer, inner) failed: %v", d)
		}
		skVar := &spec.TVar{Name: lastSk, Kind: spec.Kind{Tag: spec.KindType}, Skolem: true}
		if d := c.unify(inner, skVar, k, nil, sp(3)); d == nil || d.Code != spec.ErrEscape {
			t.Fatalf("expected F4-ESCAPE unifying lowered inner meta with inner skolem, got %v", d)
		}
	})

	// 2. Covariant Nat interval hull and Label reader-set Meet hull solving in subtype.go.
	t.Run("2_covariant_nat_and_label_hull_solving", func(t *testing.T) {
		c := newChecker(nil, realDeps, prof)
		defer c.releaseAux()
		k := newStaticEnv(nil)

		// Nat hull: Range<5,10> <= Range<?lo,?hi> and Range<2,20> <= Range<?lo,?hi> -> Range<2,20>.
		loMeta := c.freshMeta(spec.Kind{Tag: spec.KindNat})
		hiMeta := c.freshMeta(spec.Kind{Tag: spec.KindNat})
		target := &spec.TQuantity{
			Dim:  spec.DimOne(),
			Low:  spec.NatVar(fmt.Sprintf("?n%d", loMeta.ID)),
			High: spec.NatVar(fmt.Sprintf("?n%d", hiMeta.ID)),
		}
		r1 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(5), High: spec.NatConst(10)}
		r2 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(2), High: spec.NatConst(20)}
		if _, _, d := c.isSubtype(r1, target, k, nil, sp(1)); d != nil {
			t.Fatalf("first hull subtype failed: %v", d)
		}
		if _, _, d := c.isSubtype(r2, target, k, nil, sp(2)); d != nil {
			t.Fatalf("second hull subtype failed: %v", d)
		}
		resolved := c.resolveType(target, k).(*spec.TQuantity)
		if !resolved.Low.Equal(spec.NatConst(2)) || !resolved.High.Equal(spec.NatConst(20)) {
			t.Fatalf("expected hull Range<2,20>, got %s", resolved)
		}
		// Hull [2,20] must NOT fit inside [3,15].
		narrow := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(3), High: spec.NatConst(15)}
		if _, _, d := c.isSubtype(target, narrow, k, nil, sp(3)); d == nil || d.Code != spec.ErrBound {
			t.Fatalf("expected F4-BOUND for hull Range<2,20> <= Range<3,15>, got %v", d)
		}

		// Label hull: Bool@{alice,bob} <= Bool@?l and Bool@{alice,carol} <= Bool@?l -> Bool@{alice}.
		lMeta := c.freshMeta(spec.Kind{Tag: spec.KindLabel})
		targetLbl := &spec.TLabeled{
			Inner: &spec.TPrim{Kind: spec.PrimBool},
			Label: spec.VarLabel(fmt.Sprintf("?l%d", lMeta.ID)),
		}
		ab := &spec.TLabeled{Inner: &spec.TPrim{Kind: spec.PrimBool}, Label: spec.SetLabel("alice", "bob")}
		ac := &spec.TLabeled{Inner: &spec.TPrim{Kind: spec.PrimBool}, Label: spec.SetLabel("alice", "carol")}
		if _, _, d := c.isSubtype(ab, targetLbl, k, nil, sp(4)); d != nil {
			t.Fatalf("first label hull subtype failed: %v", d)
		}
		if _, _, d := c.isSubtype(ac, targetLbl, k, nil, sp(5)); d != nil {
			t.Fatalf("second label hull subtype failed: %v", d)
		}
		resLbl := c.resolveType(targetLbl, k).(*spec.TLabeled)
		if !resLbl.Label.Equal(spec.SetLabel("alice")) {
			t.Fatalf("expected label hull {alice}, got %s", resLbl.Label)
		}
		// {alice} must NOT flow to Public.
		pubBool := &spec.TLabeled{Inner: &spec.TPrim{Kind: spec.PrimBool}, Label: spec.PublicLabel()}
		if _, _, d := c.isSubtype(targetLbl, pubBool, k, nil, sp(6)); d == nil || d.Code != spec.ErrFlow {
			t.Fatalf("expected F4-FLOW for label hull {alice} <= Public, got %v", d)
		}

		// Rework regression 2a: compound Nat expression (N+1) consuming an unpinned Nat hull
		// must pin ?N so a later bound cannot move ?N and invalidate earlier equalities/proofs.
		// Trigger: f<N>(a: Int<0,N>, v: Vec<Bool,N+1>, b: Int<0,N>) with a=3, len(v)=4, b=10 -> F4-BOUND!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			nMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			nVar := spec.NatVar(fmt.Sprintf("?n%d", nMeta.ID))
			nPlus1 := nVar.Add(spec.NatConst(1))
			int0N := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: nVar}
			vecN1 := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimBool}, Low: nPlus1, High: nPlus1}

			a3 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(3), High: spec.NatConst(3)}
			v4 := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimBool}, Low: spec.NatConst(4), High: spec.NatConst(4)}
			b10 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(10), High: spec.NatConst(10)}

			if _, _, d := c2.isSubtype(a3, int0N, k, nil, sp(10)); d != nil {
				t.Fatalf("a=3 <= Int<0,?N> failed: %v", d)
			}
			if _, _, d := c2.isSubtype(v4, vecN1, k, nil, sp(11)); d != nil {
				t.Fatalf("v:Vec<Bool,4> <= Vec<Bool,?N+1> failed: %v", d)
			}
			if _, _, d := c2.isSubtype(b10, int0N, k, nil, sp(12)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND when b=10 tries to raise ?N after ?N+1 pinned ?N=3, got %v", d)
			}
			if got := c2.resolveNat(nVar, k); !got.Equal(spec.NatConst(3)) {
				t.Fatalf("expected ?N to remain pinned at 3, got %s", got)
			}
		}

		// Rework regression 2b: unifyNat on compound expression (?N+1 == 4) pins ?N so later b=10 fails F4-BOUND.
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			nMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			nVar := spec.NatVar(fmt.Sprintf("?n%d", nMeta.ID))
			nPlus1 := nVar.Add(spec.NatConst(1))
			int0N := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: nVar}
			a3 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(3), High: spec.NatConst(3)}
			b10 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(10), High: spec.NatConst(10)}

			if _, _, d := c2.isSubtype(a3, int0N, k, nil, sp(13)); d != nil {
				t.Fatalf("a=3 <= Int<0,?N> failed: %v", d)
			}
			if d := c2.unifyNat(spec.NatConst(4), nPlus1, k, nil, sp(14)); d != nil {
				t.Fatalf("unifyNat(4, ?N+1) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(b10, int0N, k, nil, sp(15)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND after unifyNat(4, ?N+1) pinned ?N=3, got %v", d)
			}
		}

		// Rework regression 2c: Int<N+1,100> with c=5 after a=3 must pin ?N=3 so b=10 fails F4-BOUND
		// (cannot accept 5 as Int<11,100>), and Fin check Range<0,?N> <= Fin<4> also pins ?N=3.
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			nMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			nVar := spec.NatVar(fmt.Sprintf("?n%d", nMeta.ID))
			int0N := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: nVar}
			intN1_100 := &spec.TQuantity{Dim: spec.DimOne(), Low: nVar.Add(spec.NatConst(1)), High: spec.NatConst(100)}
			a3 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(3), High: spec.NatConst(3)}
			c5 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(5), High: spec.NatConst(5)}
			b10 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(10), High: spec.NatConst(10)}

			if _, _, d := c2.isSubtype(a3, int0N, k, nil, sp(16)); d != nil {
				t.Fatalf("a=3 <= Int<0,?N> failed: %v", d)
			}
			if _, _, d := c2.isSubtype(c5, intN1_100, k, nil, sp(17)); d != nil {
				t.Fatalf("c=5 <= Int<?N+1,100> failed: %v", d)
			}
			if _, _, d := c2.isSubtype(b10, int0N, k, nil, sp(18)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND when b=10 tries to raise ?N after c=5 <= Int<?N+1,100>, got %v", d)
			}

			// Fin check: Range<0,?M> <= Fin<4> pins ?M=3 so later 10 <= ?M fails F4-BOUND.
			mMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			mVar := spec.NatVar(fmt.Sprintf("?n%d", mMeta.ID))
			int0M := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: mVar}
			if _, _, d := c2.isSubtype(a3, int0M, k, nil, sp(19)); d != nil {
				t.Fatalf("a=3 <= Int<0,?M> failed: %v", d)
			}
			if _, _, d := c2.isSubtype(int0M, &spec.TFin{N: spec.NatConst(4)}, k, nil, sp(20)); d != nil {
				t.Fatalf("Int<0,?M> <= Fin<4> failed: %v", d)
			}
			if _, _, d := c2.isSubtype(b10, int0M, k, nil, sp(21)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND when b=10 tries to raise ?M after Int<0,?M> <= Fin<4>, got %v", d)
			}
		}

		// Rework regression 2d: joinTypes baking an unpinned Label hull must pin it so a later
		// Meet cannot narrow the hull below the already-returned wider reader set.
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			lm := c2.freshMeta(spec.Kind{Tag: spec.KindLabel})
			lHull := &spec.TLabeled{Inner: &spec.TPrim{Kind: spec.PrimBool}, Label: spec.VarLabel(fmt.Sprintf("?l%d", lm.ID))}
			ab2 := &spec.TLabeled{Inner: &spec.TPrim{Kind: spec.PrimBool}, Label: spec.SetLabel("alice", "bob")}
			ac2 := &spec.TLabeled{Inner: &spec.TPrim{Kind: spec.PrimBool}, Label: spec.SetLabel("alice", "carol")}
			if _, _, d := c2.isSubtype(ab2, lHull, k, nil, sp(22)); d != nil {
				t.Fatalf("first label hull subtype failed: %v", d)
			}
			joined, d := c2.joinTypes(lHull, ab2, k, nil, sp(23))
			if d != nil {
				t.Fatalf("joinTypes on label hull failed: %v", d)
			}
			_, jLbl := spec.UnwrapLabel(joined)
			if !jLbl.Equal(spec.SetLabel("alice", "bob")) {
				t.Fatalf("expected joined label {alice,bob}, got %s", jLbl)
			}
			// Now ?l is pinned to {alice,bob}; narrowing with {alice,carol} must fail F4-FLOW!
			if _, _, d := c2.isSubtype(ac2, lHull, k, nil, sp(24)); d == nil || d.Code != spec.ErrFlow {
				t.Fatalf("expected F4-FLOW trying to narrow label hull after joinTypes baked {alice,bob}, got %v", d)
			}
		}

		// Rework regression 2e (Defect 1): nested-meta hull pinning in constrainNatLeq Cases 1/2.
		// 4-step sequence (Case 2 reading h.lower):
		//   (1) ?M <= ?N; (2) 3 <= ?M; (3) ?N <= 5 (pins ?M=3); (4) 10 <= ?M -> F4-BOUND!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			mMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			nMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			mVar := spec.NatVar(fmt.Sprintf("?n%d", mMeta.ID))
			nVar := spec.NatVar(fmt.Sprintf("?n%d", nMeta.ID))
			rM := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: mVar}
			rN := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: nVar}
			r3 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(3)}
			r5 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(5)}
			r10 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(10)}

			if _, _, d := c2.isSubtype(rM, rN, k, nil, sp(25)); d != nil {
				t.Fatalf("step 1 (?M <= ?N) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r3, rM, k, nil, sp(26)); d != nil {
				t.Fatalf("step 2 (3 <= ?M) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(rN, r5, k, nil, sp(27)); d != nil {
				t.Fatalf("step 3 (?N <= 5) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r10, rM, k, nil, sp(28)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND on step 4 (10 <= ?M after ?N <= 5 pinned ?M=3), got %v", d)
			}
		}
		// 4-step sequence (Case 1 reading h.upper):
		//   (1) ?N <= ?M+1; (2) ?M <= 10; (3) 5 <= ?N (pins ?M=10); (4) ?M <= 2 -> F4-BOUND!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			mMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			nMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			mVar := spec.NatVar(fmt.Sprintf("?n%d", mMeta.ID))
			nVar := spec.NatVar(fmt.Sprintf("?n%d", nMeta.ID))
			loM := &spec.TQuantity{Dim: spec.DimOne(), Low: mVar, High: spec.NatConst(100)}
			loMPlus1 := &spec.TQuantity{Dim: spec.DimOne(), Low: mVar.Add(spec.NatConst(1)), High: spec.NatConst(100)}
			loN := &spec.TQuantity{Dim: spec.DimOne(), Low: nVar, High: spec.NatConst(100)}
			lo10 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(10), High: spec.NatConst(100)}
			lo5 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(5), High: spec.NatConst(100)}
			lo2 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(2), High: spec.NatConst(100)}

			if _, _, d := c2.isSubtype(loMPlus1, loN, k, nil, sp(29)); d != nil {
				t.Fatalf("step 1 (?N <= ?M+1) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(lo10, loM, k, nil, sp(30)); d != nil {
				t.Fatalf("step 2 (?M <= 10) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(loN, lo5, k, nil, sp(31)); d != nil {
				t.Fatalf("step 3 (5 <= ?N) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(lo2, loM, k, nil, sp(32)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND on step 4 (?M <= 2 after 5 <= ?N pinned ?M=10), got %v", d)
			}
		}
		// 4-step sequence (Case 1 reading h.lower):
		//   (1) ?M <= ?N; (2) 5 <= ?M; (3) 3 <= ?N (pins ?M=5); (4) 10 <= ?M -> F4-BOUND!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			mMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			nMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			mVar := spec.NatVar(fmt.Sprintf("?n%d", mMeta.ID))
			nVar := spec.NatVar(fmt.Sprintf("?n%d", nMeta.ID))
			rM := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: mVar}
			rN := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: nVar}
			r5 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(5)}
			r3 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(3)}
			r10 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(10)}

			if _, _, d := c2.isSubtype(rM, rN, k, nil, sp(33)); d != nil {
				t.Fatalf("step 1 (?M <= ?N) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r5, rM, k, nil, sp(34)); d != nil {
				t.Fatalf("step 2 (5 <= ?M) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r3, rN, k, nil, sp(35)); d != nil {
				t.Fatalf("step 3 (3 <= ?N) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r10, rM, k, nil, sp(36)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND on step 4 (10 <= ?M after 3 <= ?N pinned ?M=5), got %v", d)
			}
		}
		// Exact 4-step Nat sequence from #103 (Case 1 reading h.lower, curLo <= lhsVal):
		//   (1) ?M <= ?N; (2) 3 <= ?M; (3) 5 <= ?N (pins ?M=3); (4) 10 <= ?M -> F4-BOUND!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			mMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			nMeta := c2.freshMeta(spec.Kind{Tag: spec.KindNat})
			mVar := spec.NatVar(fmt.Sprintf("?n%d", mMeta.ID))
			nVar := spec.NatVar(fmt.Sprintf("?n%d", nMeta.ID))
			rM := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: mVar}
			rN := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: nVar}
			r3 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(3)}
			r5 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(5)}
			r10 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(10)}

			if _, _, d := c2.isSubtype(rM, rN, k, nil, sp(45)); d != nil {
				t.Fatalf("step 1 (?M <= ?N) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r3, rM, k, nil, sp(46)); d != nil {
				t.Fatalf("step 2 (3 <= ?M) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r5, rN, k, nil, sp(47)); d != nil {
				t.Fatalf("step 3 (5 <= ?N) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(r10, rM, k, nil, sp(48)); d == nil || d.Code != spec.ErrBound {
				t.Fatalf("expected F4-BOUND on step 4 (10 <= ?M after 5 <= ?N pinned ?M=3), got %v", d)
			}
		}

		// Rework regression 2f (Defect 2): nested-meta hull pinning in constrainLabelFlow.
		// 4-step sequence (subLbl hull branch checking h.sub <= supVal):
		//   (1) Bool@?l1 <= Bool@?l2
		//   (2) Bool@{alice,bob} <= Bool@?l1
		//   (3) Bool@?l2 <= Bool@{alice}   (pins ?l1 = {alice,bob})
		//   (4) Bool@{bob,carol} <= Bool@?l1 -> F4-FLOW!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			l1Meta := c2.freshMeta(spec.Kind{Tag: spec.KindLabel})
			l2Meta := c2.freshMeta(spec.Kind{Tag: spec.KindLabel})
			b := &spec.TPrim{Kind: spec.PrimBool}
			tL1 := &spec.TLabeled{Inner: b, Label: spec.VarLabel(fmt.Sprintf("?l%d", l1Meta.ID))}
			tL2 := &spec.TLabeled{Inner: b, Label: spec.VarLabel(fmt.Sprintf("?l%d", l2Meta.ID))}
			tAB := &spec.TLabeled{Inner: b, Label: spec.SetLabel("alice", "bob")}
			tA := &spec.TLabeled{Inner: b, Label: spec.SetLabel("alice")}
			tBC := &spec.TLabeled{Inner: b, Label: spec.SetLabel("bob", "carol")}

			if _, _, d := c2.isSubtype(tL1, tL2, k, nil, sp(37)); d != nil {
				t.Fatalf("step 1 (Bool@?l1 <= Bool@?l2) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tAB, tL1, k, nil, sp(38)); d != nil {
				t.Fatalf("step 2 (Bool@{alice,bob} <= Bool@?l1) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tL2, tA, k, nil, sp(39)); d != nil {
				t.Fatalf("step 3 (Bool@?l2 <= Bool@{alice}) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tBC, tL1, k, nil, sp(40)); d == nil || d.Code != spec.ErrFlow {
				t.Fatalf("expected F4-FLOW on step 4 (Bool@{bob,carol} <= Bool@?l1 after ?l2 <= {alice} pinned ?l1={alice,bob}), got %v", d)
			}
		}
		// 4-step sequence (supLbl hull branch meeting h.sub with subVal):
		//   (1) Bool@?l1 <= Bool@?l2
		//   (2) Bool@{alice,bob} <= Bool@?l1
		//   (3) Bool@{alice,carol} <= Bool@?l2 (pins ?l1 = {alice,bob})
		//   (4) Bool@{bob,carol} <= Bool@?l1 -> F4-FLOW!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			l1Meta := c2.freshMeta(spec.Kind{Tag: spec.KindLabel})
			l2Meta := c2.freshMeta(spec.Kind{Tag: spec.KindLabel})
			b := &spec.TPrim{Kind: spec.PrimBool}
			tL1 := &spec.TLabeled{Inner: b, Label: spec.VarLabel(fmt.Sprintf("?l%d", l1Meta.ID))}
			tL2 := &spec.TLabeled{Inner: b, Label: spec.VarLabel(fmt.Sprintf("?l%d", l2Meta.ID))}
			tAB := &spec.TLabeled{Inner: b, Label: spec.SetLabel("alice", "bob")}
			tAC := &spec.TLabeled{Inner: b, Label: spec.SetLabel("alice", "carol")}
			tBC := &spec.TLabeled{Inner: b, Label: spec.SetLabel("bob", "carol")}

			if _, _, d := c2.isSubtype(tL1, tL2, k, nil, sp(41)); d != nil {
				t.Fatalf("step 1 (Bool@?l1 <= Bool@?l2) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tAB, tL1, k, nil, sp(42)); d != nil {
				t.Fatalf("step 2 (Bool@{alice,bob} <= Bool@?l1) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tAC, tL2, k, nil, sp(43)); d != nil {
				t.Fatalf("step 3 (Bool@{alice,carol} <= Bool@?l2) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tBC, tL1, k, nil, sp(44)); d == nil || d.Code != spec.ErrFlow {
				t.Fatalf("expected F4-FLOW on step 4 (Bool@{bob,carol} <= Bool@?l1 after ?l2 meet pinned ?l1={alice,bob}), got %v", d)
			}
		}
		// Exact 4-step Label sequence from #103:
		//   (1) Bool@?l1 <= Bool@?l2
		//   (2) Bool@{alice,bob} <= Bool@?l1
		//   (3) Bool@{alice,carol} <= Bool@?l2 (pins ?l1 = {alice,bob})
		//   (4) Bool@{carol} <= Bool@?l1 -> F4-FLOW!
		{
			c2 := newChecker(nil, realDeps, prof)
			defer c2.releaseAux()
			l1Meta := c2.freshMeta(spec.Kind{Tag: spec.KindLabel})
			l2Meta := c2.freshMeta(spec.Kind{Tag: spec.KindLabel})
			b := &spec.TPrim{Kind: spec.PrimBool}
			tL1 := &spec.TLabeled{Inner: b, Label: spec.VarLabel(fmt.Sprintf("?l%d", l1Meta.ID))}
			tL2 := &spec.TLabeled{Inner: b, Label: spec.VarLabel(fmt.Sprintf("?l%d", l2Meta.ID))}
			tAB := &spec.TLabeled{Inner: b, Label: spec.SetLabel("alice", "bob")}
			tAC := &spec.TLabeled{Inner: b, Label: spec.SetLabel("alice", "carol")}
			tC := &spec.TLabeled{Inner: b, Label: spec.SetLabel("carol")}

			if _, _, d := c2.isSubtype(tL1, tL2, k, nil, sp(49)); d != nil {
				t.Fatalf("step 1 (Bool@?l1 <= Bool@?l2) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tAB, tL1, k, nil, sp(50)); d != nil {
				t.Fatalf("step 2 (Bool@{alice,bob} <= Bool@?l1) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tAC, tL2, k, nil, sp(51)); d != nil {
				t.Fatalf("step 3 (Bool@{alice,carol} <= Bool@?l2) failed: %v", d)
			}
			if _, _, d := c2.isSubtype(tC, tL1, k, nil, sp(52)); d == nil || d.Code != spec.ErrFlow {
				t.Fatalf("expected F4-FLOW on step 4 (Bool@{carol} <= Bool@?l1 after ?l2 meet pinned ?l1={alice,bob}), got %v", d)
			}
		}
	})

	// 3. DAG-budgeted alias expansion rejects exponential diamond aliases with F4-LIMIT in O(V+E).
	t.Run("3_dag_budgeted_alias_bombs_F4_LIMIT", func(t *testing.T) {
		// Parameterless diamond: A0 = Bool; Ai = (A_{i-1}, A_{i-1}) for i = 1..25 (2^25 leaves).
		decls := []spec.Decl{
			&spec.TypeDecl{Name: "A0", Body: namedT("Bool"), Span: sp(1)},
		}
		for i := 1; i <= 25; i++ {
			prev := fmt.Sprintf("A%d", i-1)
			decls = append(decls, &spec.TypeDecl{
				Name: fmt.Sprintf("A%d", i),
				Body: &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT(prev), namedT(prev)}, Span: sp(i + 1)},
				Span: sp(i + 1),
			})
		}
		fPlain := &spec.File{Module: "alias_bomb_plain", Decls: decls}
		if _, d := Check(fPlain, realDeps, prof); !d.HasCode(spec.ErrLimit) {
			t.Fatalf("expected F4-LIMIT on parameterless diamond alias bomb, got: %s", d.Error())
		}

		// Parameterized diamond: type Pair<T: Type> = (T, T); P0 = Pair<Bool>; P_i = Pair<P_{i-1}> for i=1..20.
		pdecls := []spec.Decl{
			&spec.TypeDecl{
				Name:   "Pair",
				Params: []spec.BinderAST{binder("T", "Type")},
				Body:   &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("T"), namedT("T")}, Span: sp(1)},
				Span:   sp(1),
			},
			&spec.TypeDecl{Name: "P0", Body: namedT("Pair", argT(namedT("Bool"))), Span: sp(2)},
		}
		for i := 1; i <= 20; i++ {
			prev := fmt.Sprintf("P%d", i-1)
			pdecls = append(pdecls, &spec.TypeDecl{
				Name: fmt.Sprintf("P%d", i),
				Body: namedT("Pair", argT(namedT(prev))),
				Span: sp(i + 2),
			})
		}
		fParam := &spec.File{Module: "alias_bomb_param", Decls: pdecls}
		if _, d := Check(fParam, realDeps, prof); !d.HasCode(spec.ErrLimit) {
			t.Fatalf("expected F4-LIMIT on parameterized diamond alias bomb, got: %s", d.Error())
		}
	})

	// 4. Cyclic nominal rejection through parameterized wrappers, opaque wrappers, and non-empty Vec.
	t.Run("4_cyclic_nominal_wrappers_and_nonempty_vec_F4_TYPE", func(t *testing.T) {
		fParamWrap := &spec.File{
			Module: "cyc_param_wrap",
			Decls: []spec.Decl{
				&spec.RecordDecl{
					Name:   "Box",
					Params: []spec.BinderAST{binder("T", "Type")},
					Fields: []spec.FieldAST{{Name: "v", Type: namedT("T")}},
					Span:   sp(1),
				},
				&spec.RecordDecl{
					Name:   "Loop",
					Fields: []spec.FieldAST{{Name: "b", Type: namedT("Box", argT(namedT("Loop")))}},
					Span:   sp(2),
				},
			},
		}
		assertReject(t, fParamWrap, prof, spec.ErrType)

		fOpaqueWrap := &spec.File{
			Module: "cyc_opaque_wrap",
			Decls: []spec.Decl{
				&spec.TypeDecl{Name: "Wrap", Opaque: true, Body: namedT("RecLoop"), Span: sp(1)},
				&spec.RecordDecl{Name: "RecLoop", Fields: []spec.FieldAST{{Name: "w", Type: namedT("Wrap")}}, Span: sp(2)},
			},
		}
		assertReject(t, fOpaqueWrap, prof, spec.ErrType)

		fCyclicResult := &spec.File{
			Module: "cyc_result",
			Decls: []spec.Decl{
				&spec.RecordDecl{
					Name:   "BadRes",
					Fields: []spec.FieldAST{{Name: "r", Type: namedT("Result", argT(namedT("BadRes")), argT(namedT("BadRes")))}},
					Span:   sp(1),
				},
			},
		}
		assertReject(t, fCyclicResult, prof, spec.ErrType)

		// Non-empty TSeq (Low >= 1) self-cycle rejected by checkNominalCycles with F4-TYPE,
		// while empty-allowing TSeq (Low == 0) is well-founded and admitted.
		cSeq := newChecker(&spec.File{
			Module: "cyc_seq",
			Decls:  []spec.Decl{&spec.RecordDecl{Name: "InfVec", Span: sp(1)}},
		}, realDeps, prof)
		defer cSeq.releaseAux()
		infID := spec.NominalID{Module: "cyc_seq", Name: "InfVec"}
		cSeq.recordDefs["InfVec"] = &spec.RecordDefIR{
			ID: infID,
			Fields: []spec.FieldIR{{
				Name: "elems",
				Type: &spec.TSeq{Elem: &spec.TNominal{ID: infID}, Low: spec.NatConst(1), High: spec.NatConst(1)},
			}},
			Span: sp(1),
		}
		cSeq.checkNominalCycles()
		if !cSeq.diags.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE for non-empty Vec<InfVec, 1> cycle, got: %s", cSeq.diags.Error())
		}
		cSeqOK := newChecker(&spec.File{
			Module: "cyc_seq_ok",
			Decls:  []spec.Decl{&spec.RecordDecl{Name: "WinNode", Span: sp(1)}},
		}, realDeps, prof)
		defer cSeqOK.releaseAux()
		okID := spec.NominalID{Module: "cyc_seq_ok", Name: "WinNode"}
		cSeqOK.recordDefs["WinNode"] = &spec.RecordDefIR{
			ID: okID,
			Fields: []spec.FieldIR{{
				Name: "kids",
				Type: &spec.TSeq{Elem: &spec.TNominal{ID: okID}, Low: spec.NatConst(0), High: spec.NatConst(4)},
			}},
			Span: sp(1),
		}
		cSeqOK.checkNominalCycles()
		if cSeqOK.diags.HasErrors() {
			t.Fatalf("expected empty-allowing Window<WinNode, 4> to be well-founded, got: %s", cSeqOK.diags.Error())
		}
	})

	// 5. Wired hooks in core.Check: CheckCausalGraph (F4-CAUSE), EvalCostExpr (F4-BUDGET), uses & sessions hooks.
	t.Run("5_wired_cost_uses_sessions_hooks", func(t *testing.T) {
		// Unrooted ambient-clock refrain -> F4-CAUSE via wired cost.Analyzer.CheckCausalGraph.
		fUnrootedClock := &spec.File{
			Module: "wired_clock_unrooted",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name:    "tick_only",
				Ret:     namedT("Unit"),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "clock"}}},
				Body:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(2)}, Span: sp(2)}},
				Span:    sp(1),
			}},
		}
		if _, d := Check(fUnrootedClock, realDeps, prof); !d.HasCode(spec.ErrCause) {
			t.Fatalf("expected F4-CAUSE for unrooted clock refrain, got: %s", d.Error())
		}

		// Rooted clock refrain (called from an exported external-root caller) -> admitted.
		fRootedClock := &spec.File{
			Module: "wired_clock_rooted",
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Name:    "driver",
					Export:  true,
					Ret:     namedT("Unit"),
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "clock"}}},
					Body: []spec.Stmt{
						&spec.ExprStmt{Expr: call("tick_worker"), Span: sp(2)},
						&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
					},
					Span: sp(1),
				},
				&spec.RefrainDecl{
					Name:    "tick_worker",
					Ret:     namedT("Unit"),
					Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "clock"}}},
					Body:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(5)}, Span: sp(5)}},
					Span:    sp(4),
				},
			},
		}
		if _, d := Check(fRootedClock, realDeps, prof); d.HasErrors() {
			t.Fatalf("expected rooted clock refrain to be admitted, got: %s", d.Error())
		}

		// Compact profile with repeat 5000 exceeds MaxExpandedSteps=4096 via wired EvalCostExpr + CheckAdmission.
		fBudget := &spec.File{
			Module: "wired_eval_cost_budget",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "too_many_steps",
				Ret:  namedT("Unit"),
				Body: []spec.Stmt{
					&spec.RepeatStmt{
						Count: &spec.NatAST{Op: "const", Value: "5000", Span: sp(2)},
						Body: []spec.Stmt{
							&spec.BindStmt{Pattern: &spec.WildPat{Span: sp(3)}, Value: intLit("1", ""), Span: sp(3)},
						},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(4)}, Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		if _, d := Check(fBudget, realDeps, spec.CompactProfile()); !d.HasCode(spec.ErrBudget) {
			t.Fatalf("expected F4-BUDGET from wired cost.EvalCostExpr + CheckAdmission, got: %s", d.Error())
		}

		// Wired sessions.HandlerContext rejects `previous` in threaded actor with F4-ROLE.
		fThreadedPrev := &spec.File{
			Module: "wired_sessions_threaded_prev",
			Decls: []spec.Decl{
				&spec.ActorDecl{
					Role:    "worker",
					Mode:    "threaded",
					Threads: 2,
					Handlers: []spec.HandlerAST{{
						Act: "say",
						Arg: "msg",
						Body: []spec.Stmt{
							&spec.BindStmt{Pattern: &spec.VarPat{Name: "p", Span: sp(2)}, Value: &spec.PreviousExpr{Sender: "worker", Span: sp(2)}, Span: sp(2)},
							&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
						},
						Span: sp(2),
					}},
					Span: sp(1),
				},
			},
		}
		if _, d := Check(fThreadedPrev, realDeps, prof); !d.HasCode(spec.ErrRole) {
			t.Fatalf("expected F4-ROLE for previous in threaded actor via wired sessions.HandlerContext, got: %s", d.Error())
		}

		// Wired uses.Checker rejects Credential captured by escaping closure -> F4-FLOW/F4-USE.
		fCredClosure := &spec.File{
			Module: "wired_uses_cred_closure",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "escape_cred",
				Args: []spec.FieldAST{{Name: "cred", Type: namedT("Credential")}},
				Ret: &spec.FnTypeExpr{
					Ret:  namedT("Unit"),
					Span: sp(1),
				},
				Body: []spec.Stmt{
					&spec.ReturnStmt{
						Value: &spec.ClosureExpr{
							Ret: namedT("Unit"),
							Stmts: []spec.Stmt{
								&spec.BindStmt{Pattern: &spec.WildPat{Span: sp(2)}, Value: ident("cred"), Span: sp(2)},
								&spec.ReturnStmt{Value: &spec.UnitLitExpr{Span: sp(3)}, Span: sp(3)},
							},
							Span: sp(2),
						},
						Span: sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		if _, d := Check(fCredClosure, realDeps, prof); !d.HasErrors() {
			t.Fatalf("expected error capturing Credential in escaping closure via wired uses hook, got nil")
		}
	})

	// 6. Verify checkerAuxStore / releaseAux has zero memory leak across Check calls.
	t.Run("6_checker_aux_store_zero_leak", func(t *testing.T) {
		countAux := func() int {
			n := 0
			checkerAuxStore.Range(func(_, _ any) bool {
				n++
				return true
			})
			return n
		}
		before := countAux()

		validFile := &spec.File{
			Module: "aux_leak_ok",
			Decls: []spec.Decl{
				&spec.TypeDecl{Name: "AliasBool", Body: namedT("Bool"), Span: sp(1)},
				&spec.RefrainDecl{
					Name: "id_branch",
					Args: []spec.FieldAST{
						{Name: "flag", Type: namedT("Bool")},
						{Name: "x", Type: namedT("Quantity", argRaw("One"), argN("1"), argN("3"))},
					},
					Ret: namedT("Quantity", argRaw("One"), argN("0"), argN("10")),
					Body: []spec.Stmt{
						&spec.IfStmt{
							Cond: ident("flag"),
							Then: []spec.Stmt{&spec.ReturnStmt{Value: ident("x"), Span: sp(3)}},
							Else: []spec.Stmt{&spec.ReturnStmt{Value: intLit("5", ""), Span: sp(4)}},
							Span: sp(2),
						},
					},
					Span: sp(1),
				},
			},
		}
		errFile := &spec.File{
			Module: "aux_leak_err",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "bad_ret",
				Ret:  namedT("Bool"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: intLit("1", ""), Span: sp(2)}},
				Span: sp(1),
			}},
		}

		for i := 0; i < 10; i++ {
			if _, d := Check(nil, realDeps, prof); !d.HasErrors() {
				t.Fatalf("expected nil file Check error")
			}
			if _, d := Check(validFile, realDeps, prof); d.HasErrors() {
				t.Fatalf("expected validFile Check admit, got: %s", d.Error())
			}
			if _, d := Check(errFile, realDeps, prof); !d.HasErrors() {
				t.Fatalf("expected errFile Check error")
			}
		}

		after := countAux()
		if after != before {
			t.Fatalf("checkerAuxStore leaked entries across Check calls: before=%d after=%d", before, after)
		}
	})
}
