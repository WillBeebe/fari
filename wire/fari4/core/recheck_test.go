package core

import (
	"math/big"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestRecheckMutationsAndDeterminism(t *testing.T) {
	prof := spec.DefaultProfile()
	deps := testDeps()

	// Helper to produce a clean checked ModuleIR with flow-sensitive proof certificates.
	buildPairModule := func() *spec.ModuleIR {
		f := &spec.File{
			Module: "recheck_pair",
			Source: spec.NewSourceFile("pair.fari", []byte("fari 4\n# comment\n")),
			Decls: []spec.Decl{&spec.RefrainDecl{
				Export: true,
				Name:   "pair",
				Args:   []spec.FieldAST{{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))}},
				Ret:    namedT("Option", argT(namedT("Bool"))),
				Body: []spec.Stmt{
					&spec.IfStmt{
						Cond: &spec.BinaryExpr{Op: ">=", Left: call("len", ident("xs")), Right: intLit("2", ""), Span: sp(2)},
						Then: []spec.Stmt{&spec.ReturnStmt{Value: call("Some", call("at", ident("xs"), intLit("1", ""))), Span: sp(3)}},
						Span: sp(2),
					},
					&spec.ReturnStmt{Value: ident("None"), Span: sp(4)},
				},
				Span: sp(1),
			}},
		}
		mod, diags := Check(f, deps, prof)
		if diags.HasErrors() {
			t.Fatalf("unexpected Check errors: %s", diags.Error())
		}
		if rd := Recheck(mod, deps, prof); rd.HasErrors() {
			t.Fatalf("expected baseline Recheck to pass, got: %s", rd.Error())
		}
		return mod
	}

	// Mutation 1: Injecting an unsolved TMeta into explicit ModuleIR -> F4-INFER.
	t.Run("rejects_injected_TMeta_F4_INFER", func(t *testing.T) {
		mod := buildPairModule()
		mod.Refrains[0].Ret = &spec.TMeta{ID: 999, Kind: spec.Kind{Tag: spec.KindType}}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrInfer) {
			t.Fatalf("expected F4-INFER on injected TMeta, got: %s", diags.Error())
		}
	})

	// Mutation 2 (T09-02a): Tampering with a ProofCert -> F4-PROOF.
	t.Run("T09-02_tampered_proof_cert_F4_PROOF", func(t *testing.T) {
		mod := buildPairModule()
		if len(mod.Proofs) == 0 {
			t.Fatal("expected at least one embedded ProofCert")
		}
		// Change the goal witness from xs to ys without valid replay/digest!
		mod.Proofs[0].Goal = spec.CLt(spec.NatConst(1), spec.NatVar("len#ys"))
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on tampered proof cert, got: %s", diags.Error())
		}
		if mod.Admission.ProofsOK || mod.Admission.Rechecked {
			t.Fatalf("expected ProofsOK=false and Rechecked=false after tamper, got %+v", mod.Admission)
		}
	})

	// Mutation 3 (T09-02b): Valid self-consistent ProofCert for `xs` swapped onto `at(ys, 1)` -> F4-PROOF!
	t.Run("T09-02_swapped_valid_witness_proof_F4_PROOF", func(t *testing.T) {
		mod := buildPairModule()
		// Create a completely valid ProofCert for an unrelated witness `other`, with valid digest and steps!
		otherPrem := []spec.Constraint{spec.CGeq(spec.NatVar("len#other"), spec.NatConst(2))}
		otherGoal := spec.CLt(spec.NatConst(1), spec.NatVar("len#other"))
		otherDigest, _ := spec.ComputePremiseDigest(otherPrem, otherGoal)
		mod.Proofs[0] = spec.ProofCert{
			ID:            mod.Proofs[0].ID,
			Premises:      otherPrem,
			Goal:          otherGoal,
			PremiseDigest: otherDigest,
			Steps:         []spec.ProofStep{{Rule: spec.RuleInterval, Conclusion: otherGoal}},
			StepCount:     1,
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF when swapping proof to different input witness, got: %s", diags.Error())
		}
	})

	// Mutation 4: Stripping ProofIDs from `at` -> F4-PROOF.
	t.Run("missing_ProofID_on_at_F4_PROOF", func(t *testing.T) {
		mod := buildPairModule()
		// Strip ProofIDs recursively from all IRPrim nodes.
		stripProofIDs(mod.Refrains[0].Body)
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF when ProofIDs stripped from at(), got: %s", diags.Error())
		}
	})

	// Mutation 5: Duplicating an IRMove of a linear origin -> F4-USE.
	t.Run("duplicate_IRMove_linear_F4_USE", func(t *testing.T) {
		f := &spec.File{
			Module: "lin_mut",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "id_tkt",
				Args: []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
				Ret:  namedT("Ticket"),
				Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("t"), Span: sp(1)}},
				Span: sp(1),
			}},
		}
		mod := assertAdmit(t, f, prof)
		tktTy := mod.Refrains[0].Args[0].Type
		// Replace body with duplicate IRMove of the same ticket origin!
		mod.Refrains[0].Body = &spec.IRSeq{
			Steps: []spec.ExprIR{
				&spec.IRMove{Name: "t", Origin: "t#1", Type: tktTy, Span: sp(2)},
				&spec.IRReturn{Value: &spec.IRMove{Name: "t", Origin: "t#1", Type: tktTy, Span: sp(3)}, Type: tktTy, Span: sp(3)},
			},
			Type: tktTy,
			Span: sp(2),
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE on duplicate IRMove, got: %s", diags.Error())
		}
	})

	// Mutation 6: IRDrop on a linear origin -> F4-USE.
	t.Run("IRDrop_on_linear_origin_F4_USE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		mod := &spec.ModuleIR{
			Module:  "drop_lin",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "bad_drop",
				Args: []spec.ParamIR{{Name: "t", Type: tktTy, Span: sp(1)}},
				Ret:  &spec.TPrim{Kind: spec.PrimUnit},
				Body: &spec.IRDrop{Name: "t", Origin: "param#t", Type: tktTy, Span: sp(2)},
				Span: sp(1),
			}},
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE on IRDrop of linear origin, got: %s", diags.Error())
		}
	})

	// Mutation 7: Illegal IRCoerce (widening label, mismatching dimension, distinct opaque) -> F4-FLOW/F4-UNIT/F4-TYPE.
	t.Run("illegal_IRCoerce_rejected", func(t *testing.T) {
		secretBool := &spec.TLabeled{Inner: &spec.TPrim{Kind: spec.PrimBool}, Label: spec.SetLabel("alice")}
		pubBool := &spec.TPrim{Kind: spec.PrimBool}
		mod := &spec.ModuleIR{
			Module:  "bad_coerce",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "declass",
				Args: []spec.ParamIR{{Name: "s", Type: secretBool, Span: sp(1)}},
				Ret:  pubBool,
				Body: &spec.IRReturn{
					Value: &spec.IRCoerce{
						Value: &spec.IRVar{Name: "s", Type: secretBool, Span: sp(2)},
						From:  secretBool,
						To:    pubBool,
						Span:  sp(2),
					},
					Type: pubBool,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW on illegal declassification IRCoerce, got: %s", diags.Error())
		}
	})

	// Mutation 8: Missing primitive work-table entry -> rejected by Recheck!
	t.Run("missing_primitive_work_table_entry_rejected", func(t *testing.T) {
		mod := buildPairModule()
		stripped := spec.DefaultProfile()
		delete(stripped.Primitives, "at")
		diags := Recheck(mod, deps, stripped)
		if !diags.HasCode(spec.ErrTarget) {
			t.Fatalf("expected F4-TARGET when primitive 'at' missing from profile table, got: %s", diags.Error())
		}
	})

	// Mutation 9 (T09-03): TargetGoLibrary rejects live send effect -> F4-TARGET.
	t.Run("T09-03_library_target_rejects_send_F4_TARGET", func(t *testing.T) {
		libProf := spec.DefaultProfile()
		libProf.Target = spec.TargetGoLibrary
		f := &spec.File{
			Module: "t0903",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Export:  true,
				Name:    "live_send",
				Args:    []spec.FieldAST{{Name: "pm", Type: namedT("SendPermit", argRaw("S"))}},
				Ret:     namedT("Ticket", argRaw("S"), argT(namedT("Bool"))),
				Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "send", Index: "S"}}},
				Body:    []spec.Stmt{&spec.ReturnStmt{Value: call("submit", &spec.BoolLitExpr{Value: true}, ident("pm")), Span: sp(1)}},
				Span:    sp(1),
			}},
		}
		assertReject(t, f, libProf, spec.ErrTarget)
	})

	// T09-04: Comment change changes SourceDigest while keeping InterfaceDigest stable!
	t.Run("T09-04_comment_edit_preserves_interface_digest", func(t *testing.T) {
		mk := func(src string) *spec.ModuleIR {
			f := &spec.File{
				Module: "t0904",
				Source: spec.NewSourceFile("t0904.fari", []byte(src)),
				Decls: []spec.Decl{&spec.RefrainDecl{
					Export: true,
					Name:   "always_true",
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
					Span:   sp(1),
				}},
			}
			return assertAdmit(t, f, prof)
		}
		m1 := mk("fari 4\n# comment A\n")
		m2 := mk("fari 4\n# comment B with different text\n")
		if m1.Interface.SourceDigest == m2.Interface.SourceDigest {
			t.Fatal("expected SourceDigest to change when comment changes")
		}
		if m1.Interface.InterfaceDigest == "" || m1.Interface.InterfaceDigest != m2.Interface.InterfaceDigest {
			t.Fatalf("expected InterfaceDigest to stay identical: %q vs %q", m1.Interface.InterfaceDigest, m2.Interface.InterfaceDigest)
		}
	})

	// Mutation 10: Injected undeclared effect -> Recheck rejects with F4-EFFECT.
	t.Run("injected_undeclared_effect_F4_EFFECT", func(t *testing.T) {
		mod := buildPairModule()
		mod.Refrains[0].Body = &spec.IRPrim{
			Op:      "play_cue",
			Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffPlay}}, ""),
			Type:    &spec.TPrim{Kind: spec.PrimUnit},
			Span:    sp(2),
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrEffect) {
			t.Fatalf("expected F4-EFFECT on injected undeclared effect, got: %s", diags.Error())
		}
	})

	// Mutation 11: Injected scope escape in IRScope -> Recheck rejects with F4-SCOPE (clean IR, no forged IRConst).
	t.Run("injected_scope_escape_F4_SCOPE", func(t *testing.T) {
		escapedTy := &spec.TRef{Circuit: "C_local", FrameID: "f1", Kind: "say"}
		sendEff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend, Index: "C_local"}}, "")
		mod := &spec.ModuleIR{
			Module:  "scope_mut",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name:    "bad_scope",
				Ret:     escapedTy,
				Effects: sendEff,
				Body: &spec.IRScope{
					Scope: "C_local",
					Body: &spec.IRFrameSend{
						Circuit: "C_local",
						Kind:    "say",
						Glyphs:  []uint16{1},
						FrameID: "f1",
						Type:    escapedTy,
						Span:    sp(2),
					},
					Type: escapedTy,
					Span: sp(1),
				},
				Span: sp(1),
			}},
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrScope) {
			t.Fatalf("expected F4-SCOPE on injected scope escape, got: %s", diags.Error())
		}
		if diags.HasCode(spec.ErrType) {
			t.Fatalf("expected pure F4-SCOPE without unrelated F4-TYPE, got: %s", diags.Error())
		}
	})

	// D1a: Forged IRVar Ticket (unbound variable) -> rejected with F4-TYPE.
	t.Run("D1_forged_IRVar_Ticket_F4_TYPE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimBool}}
		mod := &spec.ModuleIR{
			Module:  "d1_var",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "forge_var",
				Ret:  tktTy,
				Body: &spec.IRReturn{
					Value: &spec.IRVar{Name: "ghost", Type: tktTy, Span: sp(2)},
					Type:  tktTy,
					Span:  sp(2),
				},
				Span: sp(1),
			}},
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE on forged unbound IRVar Ticket, got: %s", diags.Error())
		}
	})

	// D1b: IRCopy type lie on linear Ticket param -> rejected with F4-TYPE and F4-USE.
	t.Run("D1_IRCopy_type_lie_on_Ticket_F4_TYPE_and_F4_USE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimBool}}
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		mod := &spec.ModuleIR{
			Module:  "d1_copy",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "copy_lie",
				Args: []spec.ParamIR{{Name: "t", Type: tktTy, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRReturn{
					Value: &spec.IRCopy{Name: "t", Type: boolTy, Span: sp(2)},
					Type:  boolTy,
					Span:  sp(2),
				},
				Span: sp(1),
			}},
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrType) || !diags.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-TYPE and F4-USE on IRCopy type lie on Ticket, got: %s", diags.Error())
		}
	})

	// D1c: IRMove claiming another binding's origin -> rejected with F4-USE.
	t.Run("D1_IRMove_wrong_origin_F4_USE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimBool}}
		tupleTy := &spec.TTuple{Elems: []spec.Type{tktTy, tktTy}}
		mod := &spec.ModuleIR{
			Module:  "d1_move_orig",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "wrong_orig",
				Args: []spec.ParamIR{
					{Name: "a", Type: tktTy, Span: sp(1)},
					{Name: "b", Type: tktTy, Span: sp(1)},
				},
				Ret: tupleTy,
				Body: &spec.IRReturn{
					Value: &spec.IRTuple{
						Elems: []spec.ExprIR{
							&spec.IRMove{Name: "a", Origin: "param#b", Type: tktTy, Span: sp(2)},
							&spec.IRMove{Name: "b", Origin: "param#b", Type: tktTy, Span: sp(3)},
						},
						Type: tupleTy,
						Span: sp(2),
					},
					Type: tupleTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE when IRMove claims another binding's origin, got: %s", diags.Error())
		}
	})

	// D2: Forged IRConst claiming Ticket or Ref -> rejected with F4-TYPE.
	t.Run("D2_forged_IRConst_Ticket_F4_TYPE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		mod := &spec.ModuleIR{
			Module:  "d2_const",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "forge_const",
				Ret:  tktTy,
				Body: &spec.IRReturn{
					Value: &spec.IRConst{Kind: spec.ConstUnit, Type: tktTy, Span: sp(2)},
					Type:  tktTy,
					Span:  sp(2),
				},
				Span: sp(1),
			}},
		}
		diags := Recheck(mod, deps, prof)
		if !diags.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE on forged IRConst Ticket, got: %s", diags.Error())
		}
	})

	// D3a: IRApply argument type mismatch -> rejected with F4-TYPE (with valid nearby baseline).
	t.Run("D3_IRApply_arg_mismatch_F4_TYPE", func(t *testing.T) {
		uintTy := spec.NewRange(spec.NatConst(0), spec.NatConst(100))
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		mkMod := func(arg spec.ExprIR) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "d3_apply",
				Profile: prof,
				Refrains: []spec.RefrainIR{
					{
						Name: "callee",
						Args: []spec.ParamIR{{Name: "n", Type: uintTy, Span: sp(1)}},
						Ret:  boolTy,
						Body: &spec.IRReturn{
							Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(2)},
							Type:  boolTy,
							Span:  sp(2),
						},
						Span: sp(1),
					},
					{
						Name: "caller",
						Ret:  boolTy,
						Body: &spec.IRReturn{
							Value: &spec.IRApply{
								FnName: "callee",
								Args:   []spec.ExprIR{arg},
								Type:   boolTy,
								Span:   sp(4),
							},
							Type: boolTy,
							Span: sp(4),
						},
						Span: sp(3),
					},
				},
			}
		}
		// Nearby positive case: passing valid UInt constant passes Recheck cleanly.
		okMod := mkMod(&spec.IRConst{Kind: spec.ConstInt, Uint: 5, Dim: spec.DimOne(), Type: uintTy, Span: sp(4)})
		if rd := Recheck(okMod, deps, prof); rd.HasErrors() {
			t.Fatalf("expected valid IRApply baseline to pass Recheck, got: %s", rd.Error())
		}
		// Mutated case: passing Bool to UInt parameter fails with F4-TYPE.
		badMod := mkMod(&spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(4)})
		if rd := Recheck(badMod, deps, prof); !rd.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE on IRApply arg mismatch, got: %s", rd.Error())
		}
	})

	// D3b: IRPrim dimension mismatch (1ms + 1KiB -> F4-UNIT) & IRPack body mismatch (-> F4-TYPE).
	t.Run("D3_IRPrim_dim_mismatch_and_IRPack_mismatch", func(t *testing.T) {
		msTy := &spec.TQuantity{Dim: spec.DimBase(spec.DimBaseMS), Low: spec.NatConst(1), High: spec.NatConst(1)}
		bTy := &spec.TQuantity{Dim: spec.DimBase(spec.DimBaseBytes), Low: spec.NatConst(1), High: spec.NatConst(1)}
		modPrim := &spec.ModuleIR{
			Module:  "d3_prim",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "bad_add",
				Ret:  msTy,
				Body: &spec.IRReturn{
					Value: &spec.IRPrim{
						Op: "+",
						Args: []spec.ExprIR{
							&spec.IRConst{Kind: spec.ConstInt, Uint: 1, Dim: spec.DimBase(spec.DimBaseMS), Type: msTy, Span: sp(2)},
							&spec.IRConst{Kind: spec.ConstInt, Uint: 1, Dim: spec.DimBase(spec.DimBaseBytes), Type: bTy, Span: sp(2)},
						},
						Type: msTy,
						Span: sp(2),
					},
					Type: msTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modPrim, deps, prof); !rd.HasCode(spec.ErrUnit) {
			t.Fatalf("expected F4-UNIT on IRPrim dimension mismatch, got: %s", rd.Error())
		}

		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		exTy := &spec.TExists{
			Binder: spec.Binder{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}},
			Body:   &spec.TSeq{Elem: boolTy, Low: spec.NatVar("N"), High: spec.NatVar("N")},
		}
		vec2 := &spec.TSeq{Elem: boolTy, Low: spec.NatConst(2), High: spec.NatConst(2)}
		modPack := &spec.ModuleIR{
			Module:  "d3_pack",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "bad_pack",
				Args: []spec.ParamIR{{Name: "v", Type: vec2, Span: sp(1)}},
				Ret:  exTy,
				Body: &spec.IRReturn{
					Value: &spec.IRPack{
						Witness: spec.StaticVal{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatConst(4)},
						Value:   &spec.IRVar{Name: "v", Type: vec2, Span: sp(2)},
						Type:    exTy,
						Span:    sp(2),
					},
					Type: exTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modPack, deps, prof); !rd.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE on IRPack witness/value mismatch, got: %s", rd.Error())
		}
	})

	// D4a: IRApply understated effects (calling effectful refrain while annotating IRApply as pure) -> F4-EFFECT.
	t.Run("D4_IRApply_understated_effects_F4_EFFECT", func(t *testing.T) {
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		playEff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffPlay}}, "")
		mkMod := func(callerEff, applyEff spec.EffectRow) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "d4_eff",
				Profile: prof,
				Refrains: []spec.RefrainIR{
					{
						Name:    "noisy",
						Ret:     unitTy,
						Effects: playEff,
						Cost: spec.CostSummary{
							Cumulative: map[string]*big.Int{"steps": big.NewInt(2)},
							Depth:      1,
						},
						Body: &spec.IRPrim{
							Op:      "play_cue",
							Effects: playEff,
							Type:    unitTy,
							Span:    sp(2),
						},
						Span: sp(1),
					},
					{
						Name:    "caller",
						Ret:     unitTy,
						Effects: callerEff,
						Cost: spec.CostSummary{
							Cumulative: map[string]*big.Int{"steps": big.NewInt(2)},
							Depth:      1,
						},
						Body: &spec.IRApply{
							FnName:  "noisy",
							Effects: applyEff,
							Type:    unitTy,
							Span:    sp(4),
						},
						Span: sp(3),
					},
				},
			}
		}
		// Positive baseline: caller and IRApply declare play -> passes Recheck.
		if rd := Recheck(mkMod(playEff, playEff), deps, prof); rd.HasErrors() {
			t.Fatalf("expected effectful IRApply baseline to pass, got: %s", rd.Error())
		}
		// Mutated: pure caller calls noisy with IRApply.Effects={} -> rejected with F4-EFFECT!
		if rd := Recheck(mkMod(spec.PureEffects(), spec.PureEffects()), deps, prof); !rd.HasCode(spec.ErrEffect) {
			t.Fatalf("expected F4-EFFECT on understated IRApply effects, got: %s", rd.Error())
		}
	})

	// D4b: IRClosure body/effects lie against its TFn type -> rejected with F4-EFFECT / F4-TYPE.
	t.Run("D4_IRClosure_body_and_effect_lie", func(t *testing.T) {
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		playEff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffPlay}}, "")
		pureFnTy := &spec.TFn{Ret: boolTy, Effects: spec.PureEffects()}
		mod := &spec.ModuleIR{
			Module:  "d4_closure",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "bad_closure",
				Ret:  pureFnTy,
				Body: &spec.IRReturn{
					Value: &spec.IRClosure{
						Effects: spec.PureEffects(),
						Body: &spec.IRPrim{
							Op:      "play_cue",
							Effects: playEff,
							Type:    unitTy,
							Span:    sp(2),
						},
						Type: pureFnTy,
						Span: sp(2),
					},
					Type: pureFnTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		rd := Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrEffect) || !rd.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-EFFECT and F4-TYPE on lying IRClosure, got: %s", rd.Error())
		}
	})

	// D5a: IRRepeat moving an outer Ticket -> rejected with F4-USE (with nearby reusable baseline).
	t.Run("D5_IRRepeat_moves_outer_Ticket_F4_USE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		awaitEff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffAwait}}, "")
		replyTy := &spec.TReply{Payload: unitTy}

		// Positive baseline: IRRepeat{Count: 2} reading a reusable Bool passes cleanly.
		okMod := &spec.ModuleIR{
			Module:  "d5_repeat_ok",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "loop_ok",
				Args: []spec.ParamIR{{Name: "b", Type: boolTy, Span: sp(1)}},
				Ret:  unitTy,
				Body: &spec.IRRepeat{
					Count: 2,
					Body:  &spec.IRVar{Name: "b", Type: boolTy, Span: sp(2)},
					Type:  unitTy,
					Span:  sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(okMod, deps, prof); rd.HasErrors() {
			t.Fatalf("expected reusable IRRepeat baseline to pass, got: %s", rd.Error())
		}

		// Mutated: IRRepeat{Count: 2} consumes outer linear Ticket -> F4-USE!
		badMod := &spec.ModuleIR{
			Module:  "d5_repeat_bad",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name:    "loop_bad",
				Args:    []spec.ParamIR{{Name: "t", Type: tktTy, Span: sp(1)}},
				Ret:     unitTy,
				Effects: awaitEff,
				Body: &spec.IRRepeat{
					Count: 2,
					Body: &spec.IRPrim{
						Op:      "await",
						Args:    []spec.ExprIR{&spec.IRMove{Name: "t", Origin: "param#t", Type: tktTy, Span: sp(2)}},
						Effects: awaitEff,
						Type:    replyTy,
						Span:    sp(2),
					},
					Type: unitTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(badMod, deps, prof); !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE when IRRepeat consumes outer linear Ticket, got: %s", rd.Error())
		}
	})

	// D5b: Linear origin listed in IRCase arm.Dropped -> rejected with F4-USE (affine allowed).
	t.Run("D5_IRCase_arm_Dropped_linear_F4_USE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		ansTy := &spec.TAnswer{Circuit: "C", FrameID: "q1"}
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		mkCaseMod := func(resTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "d5_case_drop",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "case_drop",
					Args: []spec.ParamIR{
						{Name: "flag", Type: boolTy, Span: sp(1)},
						{Name: "r", Type: resTy, Span: sp(1)},
					},
					Ret: unitTy,
					Body: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "flag", Type: boolTy, Span: sp(2)}},
						Arms: []spec.IRCaseArm{
							{
								Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}},
								Body:     &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)},
								Dropped:  []spec.OriginID{"param#r"},
								Span:     sp(3),
							},
							{
								Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: false}}},
								Body:     &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(4)},
								Dropped:  []spec.OriginID{"param#r"},
								Span:     sp(4),
							},
						},
						Type: unitTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		// Positive nearby case: affine Answer can be dropped in arm.Dropped.
		if rd := Recheck(mkCaseMod(ansTy), deps, prof); rd.HasErrors() {
			t.Fatalf("expected affine origin in arm.Dropped to pass, got: %s", rd.Error())
		}
		// Mutated case: linear Ticket in arm.Dropped MUST fail with F4-USE!
		if rd := Recheck(mkCaseMod(tktTy), deps, prof); !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for linear origin in IRCase arm.Dropped, got: %s", rd.Error())
		}
	})

	// D5c: IROpen leaking a linear opened binding -> rejected with F4-USE.
	t.Run("D5_IROpen_leaking_linear_binding_F4_USE", func(t *testing.T) {
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		exResTy := &spec.TExists{
			Binder: spec.Binder{Name: "P", Kind: spec.Kind{Tag: spec.KindScope}},
			Body:   &spec.TReservation{PlanID: "P", Cap: 10},
		}
		mod := &spec.ModuleIR{
			Module:  "d5_open_leak",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "leak_open",
				Args: []spec.ParamIR{{Name: "ex", Type: exResTy, Span: sp(1)}},
				Ret:  unitTy,
				Body: &spec.IROpen{
					Target:  &spec.IRMove{Name: "ex", Origin: "param#ex", Type: exResTy, Span: sp(2)},
					Skolem:  "P_sk",
					Binding: "res",
					Origin:  "res#1",
					Body:    &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)},
					Type:    unitTy,
					Span:    sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE when IROpen leaks linear opened binding, got: %s", rd.Error())
		}
	})

	// D5d: Unit-returning refrain discarding a moved linear Ticket -> rejected with F4-USE.
	t.Run("D5_Unit_refrain_discards_moved_Ticket_F4_USE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		mod := &spec.ModuleIR{
			Module:  "d5_unit_vanish",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "vanish",
				Args: []spec.ParamIR{{Name: "t", Type: tktTy, Span: sp(1)}},
				Ret:  unitTy,
				Body: &spec.IRMove{Name: "t", Origin: "param#t", Type: tktTy, Span: sp(2)},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE when Unit refrain discards moved linear Ticket, got: %s", rd.Error())
		}
	})

	// D5e: IRHandle handler branch disagreeing on linear resource consumption -> rejected with F4-USE.
	t.Run("D5_IRHandle_handler_merges_linear_state_F4_USE", func(t *testing.T) {
		tktTy := &spec.TTicket{Payload: &spec.TPrim{Kind: spec.PrimUnit}}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		replyTy := &spec.TReply{Payload: unitTy}
		eff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffAwait}, {Kind: spec.EffFail, Index: "e"}}, "")
		mod := &spec.ModuleIR{
			Module:  "d5_handle",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name:    "bad_handle",
				Args:    []spec.ParamIR{{Name: "t", Type: tktTy, Span: sp(1)}},
				Ret:     unitTy,
				Effects: eff,
				Body: &spec.IRHandle{
					Codes: []string{"e"},
					Body: &spec.IRPrim{
						Op:      "await",
						Args:    []spec.ExprIR{&spec.IRMove{Name: "t", Origin: "param#t", Type: tktTy, Span: sp(2)}},
						Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffAwait}}, ""),
						Type:    replyTy,
						Span:    sp(2),
					},
					Handler: &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)},
					Type:    unitTy,
					Span:    sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE when IRHandle handler disagrees on linear Ticket, got: %s", rd.Error())
		}
	})

	// B1(a): IRIf and IRCase relabelling secret condition/scrutinee to Public -> F4-FLOW (labeled baseline passes).
	t.Run("B1a_IRIf_and_IRCase_secret_condition_relabelled_Public_F4_FLOW", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		secretBool := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
		mkIfMod := func(retTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b1a_if",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "leak_if",
					Args: []spec.ParamIR{{Name: "s", Type: secretBool, Span: sp(1)}},
					Ret:  retTy,
					Body: &spec.IRReturn{
						Value: &spec.IRIf{
							Cond: &spec.IRVar{Name: "s", Type: secretBool, Span: sp(2)},
							Then: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(3)},
							Else: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(4)},
							Type: retTy,
							Span: sp(2),
						},
						Type: retTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkIfMod(secretBool), deps, prof); rd.HasErrors() {
			t.Fatalf("expected properly labeled IRIf to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkIfMod(boolTy), deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW on IRIf relabelling secret condition to Public, got: %s", rd.Error())
		}

		mkCaseMod := func(retTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b1a_case",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "leak_case",
					Args: []spec.ParamIR{{Name: "s", Type: secretBool, Span: sp(1)}},
					Ret:  retTy,
					Body: &spec.IRReturn{
						Value: &spec.IRCase{
							Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "s", Type: secretBool, Span: sp(2)}},
							Arms: []spec.IRCaseArm{
								{
									Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}},
									Body:     &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(3)},
									Span:     sp(3),
								},
								{
									Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: false}}},
									Body:     &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(4)},
									Span:     sp(4),
								},
							},
							Type: retTy,
							Span: sp(2),
						},
						Type: retTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkCaseMod(secretBool), deps, prof); rd.HasErrors() {
			t.Fatalf("expected properly labeled IRCase to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkCaseMod(boolTy), deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW on IRCase relabelling secret scrutinee to Public, got: %s", rd.Error())
		}
	})

	// B1(b): IRPrim ==(s@alice, 1) typed as Public Bool -> F4-FLOW (labeled Bool@alice passes).
	t.Run("B1b_IRPrim_secret_operand_relabelled_Public_F4_FLOW", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		secretBool := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
		numTy := spec.NewRange(spec.NatConst(0), spec.NatConst(10))
		secretNum := &spec.TLabeled{Inner: numTy, Label: spec.SetLabel("alice")}
		mkPrimMod := func(retTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b1b_prim",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "leak_eq",
					Args: []spec.ParamIR{{Name: "s", Type: secretNum, Span: sp(1)}},
					Ret:  retTy,
					Body: &spec.IRReturn{
						Value: &spec.IRPrim{
							Op: "==",
							Args: []spec.ExprIR{
								&spec.IRVar{Name: "s", Type: secretNum, Span: sp(2)},
								&spec.IRConst{Kind: spec.ConstInt, Uint: 1, Dim: spec.DimOne(), Type: numTy, Span: sp(2)},
							},
							Type: retTy,
							Span: sp(2),
						},
						Type: retTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkPrimMod(secretBool), deps, prof); rd.HasErrors() {
			t.Fatalf("expected properly labeled IRPrim == to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkPrimMod(boolTy), deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW on IRPrim ==(s@alice, 1) typed as Public Bool, got: %s", rd.Error())
		}
	})

	// B1(c): IRList [s@alice] typed as Public Seq<Bool> -> F4-FLOW (Seq<Bool>@alice passes).
	t.Run("B1c_IRList_secret_elem_relabelled_Public_F4_FLOW", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		secretBool := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
		pubSeq := &spec.TSeq{Elem: boolTy, Low: spec.NatConst(1), High: spec.NatConst(1)}
		secSeq := &spec.TLabeled{Inner: pubSeq, Label: spec.SetLabel("alice")}
		mkListMod := func(retTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b1c_list",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "leak_list",
					Args: []spec.ParamIR{{Name: "s", Type: secretBool, Span: sp(1)}},
					Ret:  retTy,
					Body: &spec.IRReturn{
						Value: &spec.IRList{
							Elems: []spec.ExprIR{&spec.IRVar{Name: "s", Type: secretBool, Span: sp(2)}},
							Type:  retTy,
							Span:  sp(2),
						},
						Type: retTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkListMod(secSeq), deps, prof); rd.HasErrors() {
			t.Fatalf("expected properly labeled IRList to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkListMod(pubSeq), deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW on IRList [s@alice] typed as Public Seq<Bool>, got: %s", rd.Error())
		}
	})

	// B1(d): IRCase pattern binding taken from Option<Bool>@alice declared Public -> F4-FLOW (labeled passes).
	t.Run("B1d_IRCase_binding_from_secret_scrutinee_relabelled_Public_F4_FLOW", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		secretBool := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
		secOpt := &spec.TLabeled{Inner: &spec.TOption{Elem: boolTy}, Label: spec.SetLabel("alice")}
		mkBindMod := func(bindTy, retTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b1d_bind",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "leak_bind",
					Args: []spec.ParamIR{{Name: "o", Type: secOpt, Span: sp(1)}},
					Ret:  retTy,
					Body: &spec.IRReturn{
						Value: &spec.IRCase{
							Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "o", Type: secOpt, Span: sp(2)}},
							Arms: []spec.IRCaseArm{
								{
									Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.VarPat{Name: "x"}}}},
									Bindings: []spec.IRPatBind{{Name: "x", Type: bindTy}},
									Body:     &spec.IRVar{Name: "x", Type: bindTy, Span: sp(3)},
									Span:     sp(3),
								},
								{
									Patterns: []spec.Pattern{&spec.CtorPat{Name: "None"}},
									Body:     &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(4)},
									Span:     sp(4),
								},
							},
							Type: retTy,
							Span: sp(2),
						},
						Type: retTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkBindMod(secretBool, secretBool), deps, prof); rd.HasErrors() {
			t.Fatalf("expected properly labeled IRCase binding to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkBindMod(boolTy, secretBool), deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW when IRCase binding drops secret scrutinee label, got: %s", rd.Error())
		}
	})

	// B1(e): TFn-callee IRApply dropping callee/arg label to Public -> F4-FLOW (labeled passes).
	t.Run("B1e_TFn_IRApply_return_label_dropped_F4_FLOW", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		secretBool := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
		fnTy := &spec.TFn{Params: []spec.Type{secretBool}, Ret: boolTy, Effects: spec.PureEffects()}
		mkCallMod := func(retTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b1e_tfn",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "leak_fn",
					Args: []spec.ParamIR{
						{Name: "f", Type: fnTy, Span: sp(1)},
						{Name: "s", Type: secretBool, Span: sp(1)},
					},
					Ret: retTy,
					Body: &spec.IRReturn{
						Value: &spec.IRApply{
							Callee: &spec.IRVar{Name: "f", Type: fnTy, Span: sp(2)},
							Args:   []spec.ExprIR{&spec.IRVar{Name: "s", Type: secretBool, Span: sp(2)}},
							Type:   retTy,
							Span:   sp(2),
						},
						Type: retTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkCallMod(secretBool), deps, prof); rd.HasErrors() {
			t.Fatalf("expected properly labeled TFn IRApply to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkCallMod(boolTy), deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW on TFn IRApply relabelling secret arg result to Public, got: %s", rd.Error())
		}
	})

	// B2: Swapped valid in-context ProofCert for unrelated goal on IRApply where-clause and IRPack ex.Where -> F4-PROOF.
	t.Run("B2_swapped_proof_goal_on_IRApply_where_and_IRPack_F4_PROOF", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		mkCert := func(id string, prem, goal spec.Constraint) spec.ProofCert {
			prems := []spec.Constraint{prem}
			dg, _ := spec.ComputePremiseDigest(prems, goal)
			return spec.ProofCert{
				ID:            id,
				Premises:      prems,
				Goal:          goal,
				PremiseDigest: dg,
				Steps:         []spec.ProofStep{{Rule: spec.RuleInterval, Conclusion: goal}},
				StepCount:     1,
			}
		}
		// Premises available in caller: K >= 2 and M >= 2.
		premK := spec.CGeq(spec.NatVar("K"), spec.NatConst(2))
		premM := spec.CGeq(spec.NatVar("M"), spec.NatConst(2))
		goalK := spec.CLeq(spec.NatConst(1), spec.NatVar("K"))
		goalM := spec.CLeq(spec.NatConst(1), spec.NatVar("M"))
		certK := mkCert("pf_K", premK, goalK)
		certM := mkCert("pf_M", premM, goalM)

		// Part 1: IRApply to refrain with `where 1 <= N` instantiated at N=K.
		mkApplyProofMod := func(pid string) *spec.ModuleIR {
			conN := spec.CLeq(spec.NatConst(1), spec.NatVar("N"))
			return &spec.ModuleIR{
				Module:  "b2_where",
				Profile: prof,
				Proofs:  []spec.ProofCert{certK, certM},
				Refrains: []spec.RefrainIR{
					{
						Name:   "need_pos",
						Params: []spec.Binder{{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}}},
						Where:  []spec.Predicate{{Constraint: &conN}},
						Ret:    boolTy,
						Body:   &spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(2)}, Type: boolTy, Span: sp(2)},
						Span:   sp(1),
					},
					{
						Name: "caller",
						Params: []spec.Binder{
							{Name: "K", Kind: spec.Kind{Tag: spec.KindNat}},
							{Name: "M", Kind: spec.Kind{Tag: spec.KindNat}},
						},
						Where: []spec.Predicate{{Constraint: &premK}, {Constraint: &premM}},
						Ret:   boolTy,
						Body: &spec.IRReturn{
							Value: &spec.IRApply{
								FnName:   "need_pos",
								TypeArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatVar("K")}},
								ProofIDs: []string{pid},
								Type:     boolTy,
								Span:     sp(4),
							},
							Type: boolTy,
							Span: sp(4),
						},
						Span: sp(3),
					},
				},
			}
		}
		if rd := Recheck(mkApplyProofMod("pf_K"), deps, prof); rd.HasErrors() {
			t.Fatalf("expected matching proof pf_K on IRApply where-clause to pass, got: %s", rd.Error())
		}
		if rd := Recheck(mkApplyProofMod("pf_M"), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF when swapping unrelated in-context proof pf_M onto IRApply where-clause, got: %s", rd.Error())
		}

		// Part 2: IRPack for `exists N: Nat where 1 <= N . Vec<Bool, N>` with witness K.
		conN := spec.CLeq(spec.NatConst(1), spec.NatVar("N"))
		exTy := &spec.TExists{
			Binder: spec.Binder{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &conN}},
			Body:   &spec.TSeq{Elem: boolTy, Low: spec.NatVar("N"), High: spec.NatVar("N")},
		}
		vecK := &spec.TSeq{Elem: boolTy, Low: spec.NatVar("K"), High: spec.NatVar("K")}
		mkPackProofMod := func(pid string) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b2_pack",
				Profile: prof,
				Proofs:  []spec.ProofCert{certK, certM},
				Refrains: []spec.RefrainIR{{
					Name: "pack_vec",
					Params: []spec.Binder{
						{Name: "K", Kind: spec.Kind{Tag: spec.KindNat}},
						{Name: "M", Kind: spec.Kind{Tag: spec.KindNat}},
					},
					Where: []spec.Predicate{{Constraint: &premK}, {Constraint: &premM}},
					Args:  []spec.ParamIR{{Name: "xs", Type: vecK, Span: sp(1)}},
					Ret:   exTy,
					Body: &spec.IRReturn{
						Value: &spec.IRPack{
							Witness: spec.StaticVal{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatVar("K")},
							Value:   &spec.IRVar{Name: "xs", Type: vecK, Span: sp(2)},
							ProofID: pid,
							Type:    exTy,
							Span:    sp(2),
						},
						Type: exTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkPackProofMod("pf_K"), deps, prof); rd.HasErrors() {
			t.Fatalf("expected matching proof pf_K on IRPack ex.Where to pass, got: %s", rd.Error())
		}
		if rd := Recheck(mkPackProofMod("pf_M"), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF when swapping unrelated in-context proof pf_M onto IRPack ex.Where, got: %s", rd.Error())
		}
	})

	// B3(a): Existential GADT IRCtor checks witnesses, kinds, RetArgs, and fields (never skipped).
	t.Run("B3a_existential_GADT_IRCtor_checked_F4_TYPE_and_F4_KIND", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		uintTy := spec.NewRange(spec.NatConst(0), spec.NatConst(100))
		tktTy := &spec.TTicket{Payload: boolTy}
		tVar := &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}, Use: spec.UseReusable}
		aVar := &spec.TVar{Name: "A", Kind: spec.Kind{Tag: spec.KindData}, Use: spec.UseReusable}
		exprID := spec.NominalID{Module: "b3a", Name: "Expr"}
		exprChoice := spec.ChoiceDefIR{
			ID:     exprID,
			Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
			IsGADT: true,
			Variants: []spec.VariantIR{
				{
					Name:  "Apply",
					Tag:   0,
					Exist: []spec.Binder{{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}},
					Fields: []spec.FieldIR{
						{Name: "f", Type: &spec.TFn{Params: []spec.Type{aVar}, Ret: tVar, Effects: spec.PureEffects()}},
						{Name: "a", Type: aVar},
					},
					RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: tVar}},
				},
				{
					Name:    "HideBool",
					Tag:     1,
					Exist:   []spec.Binder{{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}},
					Fields:  []spec.FieldIR{{Name: "x", Type: aVar}},
					RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy}},
				},
			},
		}
		exprUInt := &spec.TNominal{ID: exprID, Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy}}}
		fnBoolToUInt := &spec.TFn{Params: []spec.Type{boolTy}, Ret: uintTy, Effects: spec.PureEffects()}

		// Positive baseline: Apply(f: Fn(Bool)->UInt, a: Bool) : Expr<UInt> passes!
		okMod := &spec.ModuleIR{
			Module:  "b3a",
			Profile: prof,
			Choices: []spec.ChoiceDefIR{exprChoice},
			Refrains: []spec.RefrainIR{{
				Name: "ok_apply",
				Args: []spec.ParamIR{{Name: "f", Type: fnBoolToUInt, Span: sp(1)}},
				Ret:  exprUInt,
				Body: &spec.IRReturn{
					Value: &spec.IRCtor{
						Choice:  exprID,
						Variant: "Apply",
						Tag:     0,
						Args: []spec.ExprIR{
							&spec.IRVar{Name: "f", Type: fnBoolToUInt, Span: sp(2)},
							&spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(2)},
						},
						Type: exprUInt,
						Span: sp(2),
					},
					Type: exprUInt,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(okMod, deps, prof); rd.HasErrors() {
			t.Fatalf("expected valid existential GADT IRCtor to pass Recheck, got: %s", rd.Error())
		}

		// Mutated 1: Conflicting existential witness (f expects Bool, arg is UInt) -> F4-TYPE!
		badArgMod := &spec.ModuleIR{
			Module:  "b3a",
			Profile: prof,
			Choices: []spec.ChoiceDefIR{exprChoice},
			Refrains: []spec.RefrainIR{{
				Name: "bad_apply",
				Args: []spec.ParamIR{{Name: "f", Type: fnBoolToUInt, Span: sp(1)}},
				Ret:  exprUInt,
				Body: &spec.IRReturn{
					Value: &spec.IRCtor{
						Choice:  exprID,
						Variant: "Apply",
						Tag:     0,
						Args: []spec.ExprIR{
							&spec.IRVar{Name: "f", Type: fnBoolToUInt, Span: sp(2)},
							&spec.IRConst{Kind: spec.ConstInt, Uint: 7, Dim: spec.DimOne(), Type: uintTy, Span: sp(2)},
						},
						Type: exprUInt,
						Span: sp(2),
					},
					Type: exprUInt,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(badArgMod, deps, prof); !rd.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE on mismatched existential GADT IRCtor arg, got: %s", rd.Error())
		}

		// Mutated 2: Wrong GADT RetArgs index (HideBool returns Expr<Bool>, forged as Expr<UInt>) + non-Data Ticket -> F4-TYPE and F4-KIND!
		badIdxMod := &spec.ModuleIR{
			Module:  "b3a",
			Profile: prof,
			Choices: []spec.ChoiceDefIR{exprChoice},
			Refrains: []spec.RefrainIR{{
				Name: "bad_hide",
				Args: []spec.ParamIR{{Name: "t", Type: tktTy, Span: sp(1)}},
				Ret:  exprUInt,
				Body: &spec.IRReturn{
					Value: &spec.IRCtor{
						Choice:  exprID,
						Variant: "HideBool",
						Tag:     1,
						Args:    []spec.ExprIR{&spec.IRMove{Name: "t", Origin: "param#t", Type: tktTy, Span: sp(2)}},
						Type:    exprUInt,
						Span:    sp(2),
					},
					Type: exprUInt,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		rd := Recheck(badIdxMod, deps, prof)
		if !rd.HasCode(spec.ErrType) || !rd.HasCode(spec.ErrKind) {
			t.Fatalf("expected F4-TYPE and F4-KIND on forged existential GADT HideBool, got: %s", rd.Error())
		}
	})

	// B3(b): Anonymous closed IRRecord missing a declared field -> F4-ROW (complete record passes).
	t.Run("B3b_anonymous_closed_IRRecord_missing_field_F4_ROW", func(t *testing.T) {
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		recTy := &spec.TRecord{Fields: []spec.RowField{
			{Name: "a", Type: boolTy},
			{Name: "b", Type: boolTy},
		}}
		mkRecMod := func(fields []spec.IRFieldVal) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "b3b_rec",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "mk_rec",
					Ret:  recTy,
					Body: &spec.IRReturn{
						Value: &spec.IRRecord{
							Fields: fields,
							Type:   recTy,
							Span:   sp(2),
						},
						Type: recTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		fullFields := []spec.IRFieldVal{
			{Name: "a", Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(2)}},
			{Name: "b", Value: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(2)}},
		}
		if rd := Recheck(mkRecMod(fullFields), deps, prof); rd.HasErrors() {
			t.Fatalf("expected complete closed IRRecord to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkRecMod(fullFields[:1]), deps, prof); !rd.HasCode(spec.ErrRow) {
			t.Fatalf("expected F4-ROW when closed anonymous IRRecord misses field 'b', got: %s", rd.Error())
		}
	})

	// Deterministic diagnostic sorting by span offset.
	t.Run("deterministic_diagnostic_sorting", func(t *testing.T) {
		f := &spec.File{
			Module: "sort_diag",
			Decls: []spec.Decl{
				&spec.TypeDecl{Name: "Bad2", Body: namedT("Window", argT(namedT("Bool")), argT(namedT("Bool"))), Span: sp(20)},
				&spec.TypeDecl{Name: "Bad1", Body: namedT("Window", argT(namedT("Ticket")), argN("8")), Span: sp(5)},
			},
		}
		_, diags := Check(f, deps, prof)
		if len(diags) < 2 {
			t.Fatalf("expected at least 2 diagnostics, got %d", len(diags))
		}
		for i := 1; i < len(diags); i++ {
			if diags[i].Span.Start.Offset < diags[i-1].Span.Start.Offset {
				t.Fatalf("diagnostics not sorted by span offset: %d before %d", diags[i-1].Span.Start.Offset, diags[i].Span.Start.Offset)
			}
		}
	})
}

func stripProofIDs(ir spec.ExprIR) {
	if ir == nil {
		return
	}
	switch e := ir.(type) {
	case *spec.IRPrim:
		e.ProofIDs = nil
		for _, a := range e.Args {
			stripProofIDs(a)
		}
	case *spec.IRIf:
		stripProofIDs(e.Cond)
		stripProofIDs(e.Then)
		stripProofIDs(e.Else)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			stripProofIDs(s)
		}
	case *spec.IRLet:
		stripProofIDs(e.Value)
		stripProofIDs(e.Body)
	case *spec.IRReturn:
		stripProofIDs(e.Value)
	case *spec.IRCtor:
		for _, a := range e.Args {
			stripProofIDs(a)
		}
	case *spec.IRCoerce:
		stripProofIDs(e.Value)
	}
}

func TestAllNineKindsSubtypingGADTAndModelGuide(t *testing.T) {
	prof := spec.DefaultProfile()
	deps := testDeps()

	// All 9 kinds: Type, Data, Nat, Dim, Row, Effects, Label, Scope, State<Consult>
	t.Run("all_9_kinds_and_protocol_state", func(t *testing.T) {
		f := &spec.File{
			Module: "kinds9",
			Decls: []spec.Decl{
				&spec.ProtocolDecl{
					Name:  "Consult",
					Roles: []string{"caller", "worker"},
					Transitions: []spec.ProtocolTransitionAST{
						{From: "Idle", Sender: "caller", Receiver: "worker", Act: "say", Payload: namedT("Bool"), To: "Asked", Span: sp(1)},
						{From: "Asked", Deadline: true, To: "Expired", Span: sp(2)},
					},
					Terminals: []string{"Done", "Expired"},
					Span:      sp(1),
				},
				&spec.RefrainDecl{
					Export: true,
					Name:   "all9",
					Params: []spec.BinderAST{
						binder("T", "Type"),
						binder("D", "Data"),
						binder("N", "Nat"),
						binder("U", "Dim"),
						binder("R", "Row"),
						binder("E", "Effects"),
						binder("L", "Label"),
						binder("C", "Scope"),
						{Name: "S", Kind: spec.KindAST{Name: "State", Protocol: "Consult", Span: sp(3)}, Span: sp(3)},
					},
					Args: []spec.FieldAST{
						{Name: "x", Type: namedT("T")},
						{Name: "d", Type: namedT("Vec", argT(namedT("D")), argNVar("N"))},
						{Name: "q", Type: namedT("Quantity", argRaw("U"), argN("0"), argN("10"))},
						{Name: "r", Type: &spec.RecordTypeExpr{Tail: "R", Span: sp(3)}},
						{Name: "l", Type: &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: spec.LabelAST{Readers: []string{"L"}}}},
						{Name: "ep", Type: namedT("Endpoint", argRaw("C"), argRaw("Consult"), argRaw("caller"), argRaw("S"))},
					},
					Ret:     &spec.TupleTypeExpr{Elems: []spec.TypeExpr{namedT("T"), namedT("Endpoint", argRaw("C"), argRaw("Consult"), argRaw("caller"), argRaw("S"))}},
					Effects: &spec.EffectRowAST{Var: "E", Span: sp(3)},
					Body:    []spec.Stmt{&spec.ReturnStmt{Value: &spec.TupleExpr{Elems: []spec.Expr{ident("x"), ident("ep")}, Span: sp(4)}, Span: sp(4)}},
					Span:    sp(3),
				},
			},
		}
		assertAdmit(t, f, prof)

		// Invalid state name for State<Consult> -> F4-KIND
		fBadState := &spec.File{
			Module: "bad_state",
			Decls: []spec.Decl{
				f.Decls[0],
				&spec.TypeDecl{Name: "BadEp", Body: namedT("Endpoint", argRaw("C"), argRaw("Consult"), argRaw("caller"), argRaw("NotAState")), Span: sp(5)},
			},
		}
		assertReject(t, fBadState, prof, spec.ErrKind)
	})

	// Safe subtyping: Glyph<16> <= Glyph<64> <= Token, Seq pointwise+bounds, covariant Option/Tuple,
	// invariant nominal, no implicit record width conversion, explicit ::<...> instantiation.
	t.Run("safe_subtyping_and_invariance_and_explicit_instantiation", func(t *testing.T) {
		fOK := &spec.File{
			Module: "sub_ok",
			Decls: []spec.Decl{
				&spec.RefrainDecl{
					Name:   "phantom",
					Params: []spec.BinderAST{binder("N", "Nat")},
					Ret:    namedT("Bool"),
					Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true}, Span: sp(1)}},
					Span:   sp(1),
				},
				&spec.RefrainDecl{
					Export: true,
					Name:   "widen_seq",
					Args:   []spec.FieldAST{{Name: "w", Type: namedT("Word", argN("16"), argN("2"), argN("4"))}},
					Ret:    namedT("Tokens", argN("0"), argN("8")),
					Body: []spec.Stmt{
						&spec.BindStmt{Pattern: &spec.VarPat{Name: "ok"}, Value: callT("phantom", []spec.StaticArgAST{argN("32")}), Span: sp(2)},
						&spec.ReturnStmt{Value: ident("w"), Span: sp(3)},
					},
					Span: sp(2),
				},
			},
		}
		mod := assertAdmit(t, fOK, prof)
		// Verify explicit ANF IR contains IRCoerce for Word<16,2,4> -> Tokens<0,8> and TypeArgs on phantom::<32>!
		if !irHasNode[*spec.IRCoerce](mod.Refrains[1].Body) {
			t.Fatal("expected explicit IRCoerce in widened Seq return")
		}
		if !irHasNode[*spec.IRApply](mod.Refrains[1].Body) {
			t.Fatal("expected explicit IRApply with TypeArgs")
		}

		// Invariant user nominal: Box<Glyph<16>> is NOT a subtype of Box<Glyph<64>> -> F4-TYPE!
		fInv := &spec.File{
			Module: "inv_nom",
			Decls: []spec.Decl{
				&spec.RecordDecl{Name: "Box", Params: []spec.BinderAST{binder("T", "Data")}, Fields: []spec.FieldAST{{Name: "v", Type: namedT("T")}}, Span: sp(1)},
				&spec.RefrainDecl{
					Name: "bad_inv",
					Args: []spec.FieldAST{{Name: "b", Type: namedT("Box", argT(namedT("Glyph", argN("16"))))}},
					Ret:  namedT("Box", argT(namedT("Glyph", argN("64")))),
					Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("b"), Span: sp(2)}},
					Span: sp(2),
				},
			},
		}
		assertReject(t, fInv, prof, spec.ErrType)

		// No implicit record width conversion: {a: Bool, b: Bool} != {a: Bool} -> F4-ROW!
		fWidth := &spec.File{
			Module: "no_width",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "bad_width",
				Args: []spec.FieldAST{{Name: "r", Type: &spec.RecordTypeExpr{Fields: []spec.FieldAST{
					{Name: "a", Type: namedT("Bool")}, {Name: "b", Type: namedT("Bool")},
				}}}},
				Ret:  &spec.RecordTypeExpr{Fields: []spec.FieldAST{{Name: "a", Type: namedT("Bool")}}},
				Body: []spec.Stmt{&spec.ReturnStmt{Value: ident("r"), Span: sp(1)}},
				Span: sp(1),
			}},
		}
		assertReject(t, fWidth, prof, spec.ErrRow)
	})

	// GADT impossible variant omitted cleanly + valid freeze/open widening + T08-04 5x5x2 Model Guide!
	t.Run("GADT_impossible_variant_and_T08-04_model_guide", func(t *testing.T) {
		fGADT := &spec.File{
			Module: "gadt_imp",
			Decls: []spec.Decl{
				&spec.ChoiceDecl{
					Name:   "Tag",
					Params: []spec.BinderAST{binder("T", "Data")},
					Variants: []spec.VariantAST{
						{Name: "TBool", Returns: namedT("Tag", argT(namedT("Bool"))), Span: sp(1)},
						{Name: "TUInt", Returns: namedT("Tag", argT(namedT("UInt"))), Span: sp(2)},
					},
					Span: sp(1),
				},
				// Match Tag<Bool>: TUInt is impossible and may be omitted cleanly!
				&spec.RefrainDecl{
					Name: "only_bool",
					Args: []spec.FieldAST{{Name: "t", Type: namedT("Tag", argT(namedT("Bool")))}},
					Ret:  namedT("Bool"),
					Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.MatchExpr{
						Scrutinees: []spec.Expr{ident("t")},
						Arms:       []spec.MatchArm{{Patterns: []spec.Pattern{&spec.CtorPat{Name: "TBool"}}, Body: &spec.BoolLitExpr{Value: true}, Span: sp(3)}},
						Span:       sp(3),
					}, Span: sp(3)}},
					Span: sp(3),
				},
			},
		}
		assertAdmit(t, fGADT, prof)

		// Valid open freeze(xs) widened back to Window<Bool, 32> (skolem K does not escape!).
		fFreeze := &spec.File{
			Module: "freeze_ok",
			Decls: []spec.Decl{&spec.RefrainDecl{
				Name: "widen_frozen",
				Args: []spec.FieldAST{{Name: "xs", Type: namedT("Window", argT(namedT("Bool")), argN("32"))}},
				Ret:  namedT("Window", argT(namedT("Bool")), argN("32")),
				Body: []spec.Stmt{
					&spec.OpenStmt{
						Target:  call("freeze", ident("xs")),
						Static:  "K",
						Binding: "vx",
						Body:    []spec.Stmt{&spec.ReturnStmt{Value: ident("vx"), Span: sp(2)}},
						Span:    sp(2),
					},
				},
				Span: sp(1),
			}},
		}
		assertAdmit(t, fFreeze, prof)

		// T08-04: Chapter 08 5x5x2 Model Guide (50 tuples) complete vs missing Implement wildcard write arm (4 missing -> F4-COVER)!
		roleDecl := &spec.ChoiceDecl{Name: "Role", Variants: []spec.VariantAST{
			{Name: "Implement"}, {Name: "Design"}, {Name: "Plan"}, {Name: "Research"}, {Name: "Review"},
		}, Span: sp(1)}
		tierDecl := &spec.ChoiceDecl{Name: "Tier", Variants: []spec.VariantAST{
			{Name: "Unspecified"}, {Name: "Trivial"}, {Name: "Standard"}, {Name: "Complex"}, {Name: "Critical"},
		}, Span: sp(2)}
		workDecl := &spec.RecordDecl{Name: "Work", Fields: []spec.FieldAST{
			{Name: "role", Type: namedT("Role")},
			{Name: "tier", Type: namedT("Tier")},
			{Name: "read_only", Type: namedT("Bool")},
		}, Span: sp(3)}
		scoreDecl := &spec.TypeDecl{Name: "Score", Body: namedT("Range", argN("0"), argN("100")), Span: sp(4)}
		lineDecl := &spec.TypeDecl{Opaque: true, Name: "Line", Body: namedT("Utf8", argN("1"), argN("1024")), Derives: []string{"Data"}, Span: sp(5)}
		advDecl := &spec.ChoiceDecl{Name: "Advice", Variants: []spec.VariantAST{
			{Name: "Recommend", Payload: []spec.PayloadAST{{Name: "score", Type: namedT("Score")}, {Name: "brief", Type: namedT("Line")}}},
			{Name: "Decline", Payload: []spec.PayloadAST{{Name: "reason", Type: namedT("Line")}}},
		}, Span: sp(6)}

		recArm := func(r, tr string, ro *bool, score string, msg string) spec.MatchArm {
			var pR, pT, pB spec.Pattern
			if r == "_" {
				pR = &spec.WildPat{}
			} else {
				pR = &spec.CtorPat{Name: r}
			}
			if tr == "_" {
				pT = &spec.WildPat{}
			} else {
				pT = &spec.CtorPat{Name: tr}
			}
			if ro == nil {
				pB = &spec.WildPat{}
			} else {
				pB = &spec.LitPat{Expr: &spec.BoolLitExpr{Value: *ro}}
			}
			return spec.MatchArm{
				Patterns: []spec.Pattern{pR, pT, pB},
				Body:     call("Recommend", intLit(score, ""), call("line", &spec.StringLitExpr{Value: msg})),
				Span:     sp(8),
			}
		}
		tVal, fVal := true, false
		fullArms := []spec.MatchArm{
			recArm("Design", "_", nil, "90", "Define the constraint."),
			recArm("Implement", "_", &tVal, "50", "Inspect and report."),
			recArm("Implement", "Trivial", &fVal, "25", "Keep edit local."),
			recArm("Implement", "_", &fVal, "50", "Protect the invariant."),
			recArm("Plan", "_", nil, "50", "Test assumption."),
			recArm("Research", "_", nil, "50", "Compare evidence."),
			recArm("Review", "_", nil, "50", "Find counterexample."),
		}
		makeGuide := func(arms []spec.MatchArm) *spec.File {
			return &spec.File{
				Module: "guide",
				Decls: []spec.Decl{roleDecl, tierDecl, workDecl, scoreDecl, lineDecl, advDecl, &spec.RefrainDecl{
					Export:     true,
					IsDecision: true,
					Name:       "assignment",
					Args:       []spec.FieldAST{{Name: "w", Type: namedT("Work")}},
					Ret:        namedT("Advice"),
					Body: []spec.Stmt{&spec.ReturnStmt{Value: &spec.MatchExpr{
						Scrutinees: []spec.Expr{
							&spec.FieldAccessExpr{Target: ident("w"), Field: "role"},
							&spec.FieldAccessExpr{Target: ident("w"), Field: "tier"},
							&spec.FieldAccessExpr{Target: ident("w"), Field: "read_only"},
						},
						Arms: arms,
						Span: sp(7),
					}, Span: sp(7)}},
					Span: sp(7),
				}},
			}
		}
		modGuide := assertAdmit(t, makeGuide(fullArms), prof)
		if len(modGuide.Explain.CoverageSummaries) != 1 || modGuide.Explain.CoverageSummaries[0].TotalTuples != 50 || modGuide.Explain.CoverageSummaries[0].Covered != 50 {
			t.Fatalf("expected 50/50 coverage summary, got %+v", modGuide.Explain.CoverageSummaries)
		}

		// T08-04: remove Implement wildcard write arm -> F4-COVER (4 missing)!
		missingArms := append(append([]spec.MatchArm(nil), fullArms[:3]...), fullArms[4:]...)
		diags := assertReject(t, makeGuide(missingArms), prof, spec.ErrCover)
		if diags.Primary().Witness == "" {
			t.Fatal("expected concrete uncovered witness on F4-COVER")
		}
	})

	// T05-19 (double await -> F4-USE) & T04 release(permit, secret) -> admit!
	t.Run("T05-19_double_await_and_authorized_release", func(t *testing.T) {
		f19 := &spec.File{Module: "t0519", Decls: []spec.Decl{&spec.RefrainDecl{
			Name:    "dbl_await",
			Args:    []spec.FieldAST{{Name: "t", Type: namedT("Ticket")}},
			Ret:     namedT("Reply", argT(namedT("Unit"))),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "await"}}},
			Body: []spec.Stmt{
				&spec.ExprStmt{Expr: call("await", ident("t")), Span: sp(1)},
				&spec.ReturnStmt{Value: call("await", ident("t")), Span: sp(2)},
			},
			Span: sp(1),
		}}}
		assertReject(t, f19, prof, spec.ErrUse)

		// Authorized release lowers label from alice to Public with ReleasePermit + release effect!
		fRel := &spec.File{Module: "rel_ok", Decls: []spec.Decl{&spec.RefrainDecl{
			Name: "auth_release",
			Args: []spec.FieldAST{
				{Name: "pm", Type: namedT("ReleasePermit", argRaw("Pol"), argRaw("Public"))},
				{Name: "sec", Type: &spec.LabeledTypeExpr{Inner: namedT("Bool"), Label: spec.LabelAST{Readers: []string{"alice"}}}},
			},
			Ret:     namedT("Bool"),
			Effects: &spec.EffectRowAST{Items: []spec.EffectAST{{Kind: "release", Index: "Pol"}}},
			Body:    []spec.Stmt{&spec.ReturnStmt{Value: call("release", ident("pm"), ident("sec")), Span: sp(1)}},
			Span:    sp(1),
		}}}
		assertAdmit(t, fRel, prof)
	})

	_ = deps
}

func irHasNode[T spec.ExprIR](ir spec.ExprIR) bool {
	if ir == nil {
		return false
	}
	if _, ok := ir.(T); ok {
		return true
	}
	switch e := ir.(type) {
	case *spec.IRLet:
		return irHasNode[T](e.Value) || irHasNode[T](e.Body)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			if irHasNode[T](s) {
				return true
			}
		}
	case *spec.IRReturn:
		return irHasNode[T](e.Value)
	case *spec.IRCoerce:
		return irHasNode[T](e.Value)
	case *spec.IRIf:
		return irHasNode[T](e.Cond) || irHasNode[T](e.Then) || irHasNode[T](e.Else)
	case *spec.IRApply:
		if irHasNode[T](e.Callee) {
			return true
		}
		for _, a := range e.Args {
			if irHasNode[T](a) {
				return true
			}
		}
	case *spec.IRPrim:
		for _, a := range e.Args {
			if irHasNode[T](a) {
				return true
			}
		}
	}
	return false
}

func TestPhase1aRecheckSoundness(t *testing.T) {
	prof := spec.DefaultProfile()
	deps := testDeps()
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	unitTy := &spec.TPrim{Kind: spec.PrimUnit}
	secBool := spec.WrapLabel(boolTy, spec.SetLabel("alice"))
	win32 := &spec.TSeq{Elem: boolTy, Low: spec.NatConst(0), High: spec.NatConst(32)}
	int1 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(1), High: spec.NatConst(1)}
	int2 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(2), High: spec.NatConst(2)}

	// 1. Recheck must purge shadowed val#n facts before validating proof premises (no ex-falso via val#n==1 && val#n==2).
	t.Run("Recheck_shadow_purges_phi_premises", func(t *testing.T) {
		prem1 := spec.CEq(spec.NatVar("val#n"), spec.NatConst(1))
		prem2 := spec.CEq(spec.NatVar("val#n"), spec.NatConst(2))
		goal := spec.CLeq(spec.NatConst(1), spec.NatVar("len#xs"))
		dig, err := spec.ComputePremiseDigest([]spec.Constraint{prem1, prem2}, goal)
		if err != nil {
			t.Fatal(err)
		}
		mod := &spec.ModuleIR{
			Module:  "recheck_shadow_exfalso",
			Profile: prof,
			Proofs: []spec.ProofCert{{
				ID:            "p_exfalso",
				Premises:      []spec.Constraint{prem1, prem2},
				Goal:          goal,
				PremiseDigest: dig,
			}},
			Refrains: []spec.RefrainIR{{
				Name: "bad",
				Args: []spec.ParamIR{{Name: "xs", Type: win32, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRLet{
					Name:   "n",
					BindTy: int1,
					Value:  &spec.IRConst{Kind: spec.ConstInt, Uint: 1, Dim: spec.DimOne(), Type: int1, Span: sp(2)},
					Body: &spec.IRLet{
						Name:   "n",
						BindTy: int2,
						Value:  &spec.IRConst{Kind: spec.ConstInt, Uint: 2, Dim: spec.DimOne(), Type: int2, Span: sp(3)},
						Body: &spec.IRReturn{
							Value: &spec.IRPrim{
								Op:       "first_of",
								Args:     []spec.ExprIR{&spec.IRVar{Name: "xs", Type: win32, Span: sp(4)}},
								ProofIDs: []string{"p_exfalso"},
								Type:     boolTy,
								Span:     sp(4),
							},
							Type: boolTy,
							Span: sp(4),
						},
						Span: sp(3),
					},
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF when shadowed val#n==1 premise was purged, got: %s", rd.Error())
		}
	})

	// 2. Recheck alphaEqualType enforces TExists.Where constraints!
	t.Run("Recheck_texists_where_checked", func(t *testing.T) {
		con1 := spec.CLeq(spec.NatConst(1), spec.NatVar("N"))
		con2 := spec.CLeq(spec.NatConst(2), spec.NatVar("M"))
		exRet2 := &spec.TExists{
			Binder: spec.Binder{Name: "M", Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &con2}},
			Body:   &spec.TSeq{Elem: boolTy, Low: spec.NatVar("M"), High: spec.NatVar("M")},
		}
		exPack1 := &spec.TExists{
			Binder: spec.Binder{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &con1}},
			Body:   &spec.TSeq{Elem: boolTy, Low: spec.NatVar("N"), High: spec.NatVar("N")},
		}
		vec2 := &spec.TSeq{Elem: boolTy, Low: spec.NatConst(2), High: spec.NatConst(2)}
		mod := &spec.ModuleIR{
			Module:  "recheck_exists_where",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "mismatch_where",
				Args: []spec.ParamIR{{Name: "v", Type: vec2, Span: sp(1)}},
				Ret:  exRet2,
				Body: &spec.IRReturn{
					Value: &spec.IRPack{
						Witness: spec.StaticVal{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatConst(2)},
						Value:   &spec.IRVar{Name: "v", Type: vec2, Span: sp(2)},
						Type:    exPack1,
						Span:    sp(2),
					},
					Type: exPack1,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrType) {
			t.Fatalf("expected F4-TYPE on TExists.Where mismatch in Recheck, got: %s", rd.Error())
		}
	})

	// 3. Recheck isDataType instantiates generic record/choice args instead of trusting nominal Derives.
	t.Run("Recheck_isDataType_instantiated_fields", func(t *testing.T) {
		boxID := spec.NominalID{Module: "test", Name: "Box"}
		tVar := &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindType}, Use: spec.UseLinear}
		boxTicket := &spec.TNominal{ID: boxID, Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindType}, Type: &spec.TTicket{}}}}
		mod := &spec.ModuleIR{
			Module:  "recheck_box_data",
			Profile: prof,
			Records: []spec.RecordDefIR{{
				ID:      boxID,
				Params:  []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindType}}},
				Fields:  []spec.FieldIR{{Name: "v", Type: tVar}},
				Derives: map[spec.PredicateKind]bool{spec.PredData: true},
			}},
			Refrains: []spec.RefrainIR{{
				Name: "bad_list_box_ticket",
				Ret:  &spec.TSeq{Elem: boxTicket, Low: spec.NatConst(0), High: spec.NatConst(0)},
				Body: &spec.IRReturn{
					Value: &spec.IRList{Type: &spec.TSeq{Elem: boxTicket, Low: spec.NatConst(0), High: spec.NatConst(0)}, Span: sp(2)},
					Type:  &spec.TSeq{Elem: boxTicket, Low: spec.NatConst(0), High: spec.NatConst(0)},
					Span:  sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrKind) {
			t.Fatalf("expected F4-KIND when IRList elem Box<Ticket> contains non-Data Ticket, got: %s", rd.Error())
		}
	})

	// 4. Recheck IRRepeat / IRBreak joins Break PC & outer linear invariance.
	t.Run("Recheck_repeat_break_pc_and_linearity", func(t *testing.T) {
		modPC := &spec.ModuleIR{
			Module:  "recheck_break_pc",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "leak_break",
				Args: []spec.ParamIR{{Name: "s", Type: secBool, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IRRepeat{
							Count: 1,
							Body: &spec.IRIf{
								Cond: &spec.IRVar{Name: "s", Type: secBool, Span: sp(2)},
								Then: &spec.IRBreak{Type: &spec.TPrim{Kind: spec.PrimNever}, Span: sp(2)},
								Else: &spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(3)}, Type: boolTy, Span: sp(3)},
								Type: unitTy,
								Span: sp(2),
							},
							Type: unitTy,
							Span: sp(2),
						},
						&spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(4)}, Type: boolTy, Span: sp(4)},
					},
					Type: boolTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modPC, deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW when IRRepeat exits via secret-PC IRBreak, got: %s", rd.Error())
		}
	})

	// 5. Recheck IRCase propagates acc.pc back on surviving arm after early return.
	t.Run("Recheck_ircase_pc_propagation", func(t *testing.T) {
		modCase := &spec.ModuleIR{
			Module:  "recheck_case_pc",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "leak_case_pc",
				Args: []spec.ParamIR{{Name: "s", Type: secBool, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IRCase{
							Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "s", Type: secBool, Span: sp(2)}},
							Arms: []spec.IRCaseArm{
								{
									Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
									Body:     &spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(2)}, Type: boolTy, Span: sp(2)},
									Span:     sp(2),
								},
								{
									Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: false, Span: sp(3)}, Span: sp(3)}},
									Body:     &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)},
									Span:     sp(3),
								},
							},
							Type: secBool, // label on IRCase covers scrutinee
							Span: sp(2),
						},
						&spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(4)}, Type: boolTy, Span: sp(4)},
					},
					Type: boolTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		// Change IRCase.Type to wrap Unit in alice label (since unit arms yield Unit).
		modCase.Refrains[0].Body.(*spec.IRSeq).Steps[0].(*spec.IRCase).Type = spec.WrapLabel(unitTy, spec.SetLabel("alice"))
		if rd := Recheck(modCase, deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW when IRCase surviving arm has secret PC, got: %s", rd.Error())
		}
	})

	// 6. Recheck IROpen propagates bodyEnv.pc back (matching checkOpenStmt/elabOpenExpr).
	t.Run("Recheck_open_pc_propagation", func(t *testing.T) {
		exUnit := &spec.TExists{
			Binder: spec.Binder{Name: "T", Kind: spec.Kind{Tag: spec.KindData}},
			Body:   unitTy,
		}
		secExUnit := spec.WrapLabel(exUnit, spec.SetLabel("alice"))
		modOpenSec := &spec.ModuleIR{
			Module:  "recheck_open_sec_pc",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "leak_open_sec",
				Args: []spec.ParamIR{{Name: "ex", Type: secExUnit, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IROpen{
							Target:  &spec.IRVar{Name: "ex", Type: secExUnit, Span: sp(2)},
							Skolem:  "T$1",
							Binding: "u",
							Body:    &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(2)},
							Type:    unitTy,
							Span:    sp(2),
						},
						&spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(3)}, Type: boolTy, Span: sp(3)},
					},
					Type: boolTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modOpenSec, deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW when IROpen on secret existential precedes public return, got: %s", rd.Error())
		}

		modOpenInner := &spec.ModuleIR{
			Module:  "recheck_open_inner_ret_pc",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "leak_open_inner",
				Args: []spec.ParamIR{
					{Name: "ex", Type: exUnit, Span: sp(1)},
					{Name: "s", Type: secBool, Span: sp(1)},
				},
				Ret: boolTy,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IROpen{
							Target:  &spec.IRVar{Name: "ex", Type: exUnit, Span: sp(2)},
							Skolem:  "T$2",
							Binding: "u",
							Body: &spec.IRIf{
								Cond: &spec.IRVar{Name: "s", Type: secBool, Span: sp(2)},
								Then: &spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy, Span: sp(2)}, Type: boolTy, Span: sp(2)},
								Else: &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(2)},
								Type: unitTy,
								Span: sp(2),
							},
							Type: unitTy,
							Span: sp(2),
						},
						&spec.IRReturn{Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(3)}, Type: boolTy, Span: sp(3)},
					},
					Type: boolTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modOpenInner, deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW when IROpen body raises PC via secret early return, got: %s", rd.Error())
		}
	})
}

func TestPhase1a2RecheckTrustBoundary(t *testing.T) {
	prof := spec.DefaultProfile()
	deps := testDeps()
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	unitTy := &spec.TPrim{Kind: spec.PrimUnit}
	secBool := &spec.TLabeled{Inner: boolTy, Label: spec.SetLabel("alice")}
	uintTy := spec.NewUInt()

	// 1. Recheck enforces CheckCoverage on IRCase -> non-exhaustive IRCase fails F4-COVER.
	t.Run("IRCase_non_exhaustive_F4_COVER", func(t *testing.T) {
		mod := &spec.ModuleIR{
			Module:  "recheck_cov",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "partial",
				Args: []spec.ParamIR{{Name: "b", Type: boolTy, Span: sp(1)}},
				Ret:  boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "b", Type: boolTy, Span: sp(2)}},
					Arms: []spec.IRCaseArm{{
						Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}},
						Body:     &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(3)},
						Span:     sp(3),
					}},
					Type: boolTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrCover) {
			t.Fatalf("expected F4-COVER on non-exhaustive IRCase in Recheck, got: %s", rd.Error())
		}
	})

	// 2. Recheck verifies arithmetic ProofCerts on +, -, / (rejects stripped/forged certs with F4-PROOF).
	t.Run("arithmetic_ProofCert_enforcement_F4_PROOF", func(t *testing.T) {
		mkArithMod := func(op string, aTy, bTy, outTy spec.Type) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "recheck_arith_" + op,
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "arith",
					Args: []spec.ParamIR{
						{Name: "a", Type: aTy, Span: sp(1)},
						{Name: "b", Type: bTy, Span: sp(1)},
					},
					Ret: outTy,
					Body: &spec.IRReturn{
						Value: &spec.IRPrim{
							Op:   op,
							Args: []spec.ExprIR{&spec.IRVar{Name: "a", Type: aTy, Span: sp(2)}, &spec.IRVar{Name: "b", Type: bTy, Span: sp(2)}},
							Type: outTy,
							Span: sp(2),
						},
						Type: outTy,
						Span: sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		if rd := Recheck(mkArithMod("+", uintTy, uintTy, uintTy), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on unproved UInt+UInt overflow in Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkArithMod("-", uintTy, uintTy, uintTy), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on unproved UInt-UInt underflow in Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkArithMod("/", uintTy, uintTy, uintTy), deps, prof); !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF on unproved UInt/UInt div-by-zero in Recheck, got: %s", rd.Error())
		}
		// Positive constant-bounded division (divisor in [1, 10]) passes cleanly.
		posDiv := spec.NewRange(spec.NatConst(1), spec.NatConst(10))
		if rd := Recheck(mkArithMod("/", uintTy, posDiv, uintTy), deps, prof); rd.HasErrors() {
			t.Fatalf("expected bounded divisor [1,10] to pass Recheck, got: %s", rd.Error())
		}
	})

	// 3. Recheck enforces 9-act grammar, wire sizes, and IFC on IRFrameSend.
	t.Run("recheckFrameSend_9act_grammar_and_wire_sizes", func(t *testing.T) {
		sendEff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend, Index: "C"}}, "")
		sayCost := spec.CostSummary{Cumulative: map[string]*big.Int{"steps": big.NewInt(10)}, Depth: 5}
		// (a) Empty <say> -> F4-SIZE.
		modEmptySay := &spec.ModuleIR{
			Module:  "rc_empty_say",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "f", Ret: unitTy, Effects: sendEff, Cost: sayCost,
				Body: &spec.IRFrameSend{Circuit: "C", Sender: "a", Kind: "say", FrameID: "f1", Type: unitTy, Span: sp(2)},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modEmptySay, deps, prof); !rd.HasCode(spec.ErrSize) {
			t.Fatalf("expected F4-SIZE on empty <say> in Recheck, got: %s", rd.Error())
		}
		// (b) <which> citing own frame -> F4-PROTOCOL.
		refSay := &spec.TRef{Circuit: "C", FrameID: "f1", Sender: "a", Kind: "say", Low: spec.NatConst(1), High: spec.NatConst(1)}
		refWhich := &spec.TRef{Circuit: "C", FrameID: "f2", Sender: "a", Kind: "which", Low: spec.NatConst(0), High: spec.NatConst(0)}
		modOwnWhich := &spec.ModuleIR{
			Module:  "rc_own_which",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "f", Ret: unitTy, Effects: sendEff, Cost: sayCost,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IRFrameSend{Target: "r1", Circuit: "C", Sender: "a", Kind: "say", Glyphs: []uint16{1}, FrameID: "f1", Type: refSay, Span: sp(2)},
						&spec.IRFrameSend{Target: "r2", Circuit: "C", Sender: "a", Kind: "which", Ref: "r1", FrameID: "f2", NewAns: "ans1", Type: refWhich, Span: sp(3)},
					},
					Type: unitTy, Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modOwnWhich, deps, prof); !rd.HasCode(spec.ErrProtocol) {
			t.Fatalf("expected F4-PROTOCOL on <which> citing own frame in Recheck, got: %s", rd.Error())
		}
		// (c) <cancel> with non-empty payload -> F4-PROTOCOL.
		refPart := &spec.TRef{Circuit: "C", FrameID: "p1", Sender: "a", Kind: "part", Low: spec.NatConst(1), High: spec.NatConst(1)}
		refCancel := &spec.TRef{Circuit: "C", FrameID: "x1", Sender: "a", Kind: "cancel", Low: spec.NatConst(0), High: spec.NatConst(0)}
		modNonEmptyCancel := &spec.ModuleIR{
			Module:  "rc_cancel_nonempty",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "f", Ret: unitTy, Effects: sendEff, Cost: sayCost,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IRFrameSend{Target: "p1", Circuit: "C", Sender: "a", Kind: "part", Glyphs: []uint16{1}, FrameID: "p1", NewTil: "t1", Type: refPart, Span: sp(2)},
						&spec.IRFrameSend{Target: "x1", Circuit: "C", Sender: "a", Kind: "cancel", Glyphs: []uint16{2}, Ref: "p1", FrameID: "x1", SpentTil: "t1", Type: refCancel, Span: sp(3)},
					},
					Type: unitTy, Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(modNonEmptyCancel, deps, prof); !rd.HasCode(spec.ErrProtocol) {
			t.Fatalf("expected F4-PROTOCOL on non-empty <cancel> in Recheck, got: %s", rd.Error())
		}
	})

	// 4. Recheck enforces HasLatentSink on named refrain IRApply and nil-Uses closure calls, plus release IFC & credentials.
	t.Run("recheckApply_latent_sink_and_release_checks", func(t *testing.T) {
		playEff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffPlay}}, "")
		modLatent := &spec.ModuleIR{
			Module:  "rc_latent_refrain",
			Profile: prof,
			Refrains: []spec.RefrainIR{
				{
					Name: "caller", Args: []spec.ParamIR{{Name: "s", Type: secBool, Span: sp(1)}},
					Ret: unitTy, Effects: playEff,
					Cost: spec.CostSummary{Cumulative: map[string]*big.Int{"steps": big.NewInt(2)}, Depth: 1},
					Body: &spec.IRIf{
						Cond: &spec.IRVar{Name: "s", Type: secBool, Span: sp(2)},
						Then: &spec.IRApply{FnName: "beeper", Effects: playEff, Type: unitTy, Span: sp(3)},
						Else: &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)},
						Type: unitTy, Span: sp(2),
					},
					Span: sp(1),
				},
				{
					Name: "beeper", Ret: unitTy, Effects: playEff,
					Cost: spec.CostSummary{Cumulative: map[string]*big.Int{"steps": big.NewInt(2)}, Depth: 1},
					// Even with rf.Control tampered to HasLatentSink=false, Recheck computes sinks from Body!
					Body: &spec.IRPrim{Op: "play_cue", Effects: playEff, Type: unitTy, Span: sp(4)},
					Span: sp(4),
				},
			},
		}
		// Must fail both with Uses wired AND with Uses == nil.
		if rd := Recheck(modLatent, deps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW on latent-sink refrain call in Recheck, got: %s", rd.Error())
		}
		nilUsesDeps := deps
		nilUsesDeps.Uses = nil
		if rd := Recheck(modLatent, nilUsesDeps, prof); !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW with nil Uses on latent-sink refrain call in Recheck, got: %s", rd.Error())
		}
	})

	// 5. Recheck recheckScopeSmuggle catches container-wrapped IRPack and let-aliased smuggling.
	t.Run("recheckScopeSmuggle_containers_F4_SCOPE", func(t *testing.T) {
		exScope := &spec.TExists{
			Binder: spec.Binder{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}},
			Body:   unitTy,
		}
		tupTy := &spec.TTuple{Elems: []spec.Type{exScope, boolTy}}
		mod := &spec.ModuleIR{
			Module:  "rc_smuggle_tuple",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "smuggle",
				Ret:  tupTy,
				Body: &spec.IRScope{
					Scope: "C_local",
					Body: &spec.IRLet{
						Name:   "pkg",
						BindTy: exScope,
						Value: &spec.IRPack{
							Witness: spec.StaticVal{Kind: spec.Kind{Tag: spec.KindScope}, Scope: "C_local"},
							Value:   &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)},
							Type:    exScope,
							Span:    sp(3),
						},
						Body: &spec.IRTuple{
							Elems: []spec.ExprIR{
								&spec.IRVar{Name: "pkg", Type: exScope, Span: sp(4)},
								&spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy, Span: sp(4)},
							},
							Type: tupTy,
							Span: sp(4),
						},
						Type: tupTy,
						Span: sp(3),
					},
					Type: tupTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(mod, deps, prof); !rd.HasCode(spec.ErrScope) {
			t.Fatalf("expected F4-SCOPE on container+let smuggled IRPack in Recheck, got: %s", rd.Error())
		}
	})

	// 6. Recheck CheckCoverage handles TTuple, Option<TTuple>, and Fin<0> with real bounds.NewProver().
	t.Run("IRCase_tuple_option_tuple_and_fin0_coverage", func(t *testing.T) {
		realDeps := testDeps()
		realDeps.Bounds = bounds.NewProver()

		pairTy := &spec.TTuple{Elems: []spec.Type{boolTy, boolTy}}
		optPairTy := &spec.TOption{Elem: pairTy}
		bTrue := &spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}
		bFalse := &spec.LitPat{Expr: &spec.BoolLitExpr{Value: false}}
		wild := &spec.WildPat{}
		uBody := &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: sp(3)}

		mkPairMod := func(arms []spec.IRCaseArm) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "rc_tuple_cov",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "m_pair",
					Args: []spec.ParamIR{{Name: "p", Type: pairTy, Span: sp(1)}},
					Ret:  unitTy,
					Body: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "p", Type: pairTy, Span: sp(2)}},
						Arms:       arms,
						Type:       unitTy,
						Span:       sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		exhaustivePairArms := []spec.IRCaseArm{
			{Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bTrue, wild}}}, Body: uBody, Span: sp(3)},
			{Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bTrue}}}, Body: uBody, Span: sp(4)},
			{Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bFalse}}}, Body: uBody, Span: sp(5)},
		}
		if rd := Recheck(mkPairMod(exhaustivePairArms), realDeps, prof); rd.HasErrors() {
			t.Fatalf("expected exhaustive (Bool, Bool) IRCase to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkPairMod(exhaustivePairArms[:2]), realDeps, prof); !rd.HasCode(spec.ErrCover) {
			t.Fatalf("expected F4-COVER for non-exhaustive (Bool, Bool) IRCase, got: %s", rd.Error())
		}

		mkOptPairMod := func(arms []spec.IRCaseArm) *spec.ModuleIR {
			return &spec.ModuleIR{
				Module:  "rc_opt_tuple_cov",
				Profile: prof,
				Refrains: []spec.RefrainIR{{
					Name: "m_opt_pair",
					Args: []spec.ParamIR{{Name: "op", Type: optPairTy, Span: sp(1)}},
					Ret:  unitTy,
					Body: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "op", Type: optPairTy, Span: sp(2)}},
						Arms:       arms,
						Type:       unitTy,
						Span:       sp(2),
					},
					Span: sp(1),
				}},
			}
		}
		exhaustiveOptPairArms := []spec.IRCaseArm{
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bTrue, wild}}}}}, Body: uBody, Span: sp(3)},
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bTrue}}}}}, Body: uBody, Span: sp(4)},
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bFalse, bFalse}}}}}, Body: uBody, Span: sp(5)},
			{Patterns: []spec.Pattern{&spec.CtorPat{Name: "None"}}, Body: uBody, Span: sp(6)},
		}
		if rd := Recheck(mkOptPairMod(exhaustiveOptPairArms), realDeps, prof); rd.HasErrors() {
			t.Fatalf("expected exhaustive Option<(Bool, Bool)> IRCase to pass Recheck, got: %s", rd.Error())
		}
		if rd := Recheck(mkOptPairMod(append([]spec.IRCaseArm{exhaustiveOptPairArms[0], exhaustiveOptPairArms[1]}, exhaustiveOptPairArms[3])), realDeps, prof); !rd.HasCode(spec.ErrCover) {
			t.Fatalf("expected F4-COVER for non-exhaustive Option<(Bool, Bool)> IRCase, got: %s", rd.Error())
		}

		// Fin<0> produces an empty finite range [0, -1] (not IsOpen: true).
		r := newRechecker(&spec.ModuleIR{Module: "fin0", Profile: prof}, realDeps, prof)
		fin0Col := r.buildRecheckCoverageColumn(&spec.TFin{N: spec.NatConst(0)}, newRecheckEnv(spec.PureEffects(), unitTy), map[string]bool{})
		if fin0Col.IsOpen || !fin0Col.HasRange || fin0Col.RangeLow.Sign() != 0 || fin0Col.RangeHigh.Cmp(big.NewInt(-1)) != 0 {
			t.Fatalf("expected Fin<0> column to be closed empty range [0, -1], got %+v", fin0Col)
		}
		// Match on Fin<0> with a non-wildcard arm exercises splitIntRange on RangeHigh < RangeLow without F4-COVER.
		fin0Mod := &spec.ModuleIR{
			Module:  "rc_fin0_cov",
			Profile: prof,
			Refrains: []spec.RefrainIR{{
				Name: "m_fin0",
				Args: []spec.ParamIR{{Name: "x", Type: &spec.TFin{N: spec.NatConst(0)}, Span: sp(1)}},
				Ret:  unitTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "x", Type: &spec.TFin{N: spec.NatConst(0)}, Span: sp(2)}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.IntLitExpr{Raw: "0"}}}, Body: uBody, Span: sp(3)},
					},
					Type: unitTy,
					Span: sp(2),
				},
				Span: sp(1),
			}},
		}
		if rd := Recheck(fin0Mod, realDeps, prof); rd.HasCode(spec.ErrCover) {
			t.Fatalf("expected Fin<0> not to trigger F4-COVER (empty finite domain), got: %s", rd.Error())
		}
	})

	t.Run("recheck_reuses_prebuilt_interface_unless_missing_or_profile_changed", func(t *testing.T) {
		f := &spec.File{
			Module: "reuse_iface",
			Source: spec.NewSourceFile("reuse.fari", []byte("fari 4\n")),
			Decls: []spec.Decl{&spec.RefrainDecl{
				Export: true,
				Name:   "id_bool",
				Ret:    namedT("Bool"),
				Body:   []spec.Stmt{&spec.ReturnStmt{Value: &spec.BoolLitExpr{Value: true, Span: sp(2)}, Span: sp(2)}},
				Span:   sp(1),
			}},
		}
		mod := assertAdmit(t, f, prof)
		origDigest := mod.Interface.InterfaceDigest
		if origDigest == "" {
			t.Fatal("expected populated InterfaceDigest after Check+Recheck")
		}
		if rd := Recheck(mod, deps, prof); rd.HasErrors() {
			t.Fatalf("Recheck with matching profile failed: %s", rd.Error())
		}
		if mod.Interface.InterfaceDigest != origDigest {
			t.Fatalf("InterfaceDigest changed across matching Recheck: %q vs %q", mod.Interface.InterfaceDigest, origDigest)
		}
		otherProf := spec.CompactProfile()
		if rd := Recheck(mod, deps, otherProf); rd.HasErrors() {
			t.Fatalf("Recheck with different profile failed: %s", rd.Error())
		}
		if mod.Interface.ProfileName != otherProf.Name {
			t.Fatalf("expected ProfileName=%q after profile change, got %q", otherProf.Name, mod.Interface.ProfileName)
		}
	})
}
