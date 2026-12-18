package core

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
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
