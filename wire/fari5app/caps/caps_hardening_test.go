package caps_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestCapsFailClosedUnsupportedOpsAndExactSpans(t *testing.T) {
	spOp := testSpan(211, 7)

	t.Run("unknown_expr_kind_rejected_with_exact_span", func(t *testing.T) {
		p := ir.NewProgram("unk_expr")
		p.Functions = []ir.FuncDecl{{
			Name: "f", Export: true, Return: ir.TInt64(),
			Body: &ir.Expr{Kind: ir.ExprKind("future_op"), Type: ir.TInt64(), Span: spOp},
			Span: testSpan(200, 1),
		}}
		for _, target := range []caps.TargetKind{caps.TargetJSESM, caps.TargetPython, caps.TargetErlangOTP} {
			rep, diags := caps.Admit(p, target)
			if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
				t.Fatalf("expected ErrTarget for unknown ExprKind on %s, got %v", target, diags)
			}
			var matched bool
			for _, d := range diags {
				if d.Code == ir.ErrTarget && d.Span == spOp {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("expected ErrTarget at span %s on %s, got %v", spOp, target, diags)
			}
		}
	})

	t.Run("unknown_stmt_and_sub_op_rejected_at_exact_span", func(t *testing.T) {
		cases := []struct {
			name string
			body *ir.Expr
		}{
			{
				name: "unknown_unary",
				body: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.UnaryOp("bogus_un"), Value: ir.EInt(1, ir.TInt64(), testSpan(1, 1)), Type: ir.TInt64(), Span: spOp},
			},
			{
				name: "unknown_binary",
				body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.BinOp("bogus_bin"), Left: ir.EInt(1, ir.TInt64(), testSpan(1, 1)), Right: ir.EInt(2, ir.TInt64(), testSpan(1, 1)), Type: ir.TInt64(), Span: spOp},
			},
			{
				name: "unknown_string_op",
				body: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StringOp("bogus_str"), Target: ir.EStr("a", 8, testSpan(1, 1)), Type: ir.TInt64(), Span: spOp},
			},
			{
				name: "unknown_bytes_op",
				body: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesOp("bogus_bytes"), Target: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBytes, BytesVal: []byte{1}, Type: ir.TBytes(0, 8), Span: testSpan(1, 1)}, Type: ir.TInt64(), Span: spOp},
			},
			{
				name: "unknown_regex_op",
				body: &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexOp("bogus_rx"), Pattern: "a", Target: ir.EStr("a", 8, testSpan(1, 1)), Type: ir.TBool(), Span: spOp},
			},
			{
				name: "unknown_json_op",
				body: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonOp("bogus_json"), Target: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNull, Type: ir.TJsonValue(2, 4), Span: testSpan(1, 1)}, Type: ir.TBool(), Span: spOp},
			},
			{
				name: "unknown_time_op",
				body: &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeOp("bogus_time"), Target: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 1, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: testSpan(1, 1)}, Type: ir.TInt64(), Span: spOp},
			},
			{
				name: "unknown_stmt_kind",
				body: &ir.Expr{
					Kind:  ir.ExprBlock,
					Stmts: []*ir.Stmt{{Kind: ir.StmtKind("bogus_stmt"), Span: spOp}},
					Body:  ir.EInt(1, ir.TInt64(), testSpan(1, 1)),
					Type:  ir.TInt64(),
					Span:  testSpan(1, 1),
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := ir.NewProgram("bad_" + tc.name)
				p.Functions = []ir.FuncDecl{{Name: "f", Export: true, Return: ir.TInt64(), Body: tc.body, Span: testSpan(1, 1)}}
				rep, diags := caps.Admit(p, caps.TargetJSESM)
				if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
					t.Fatalf("expected ErrTarget for %s, got %v", tc.name, diags)
				}
				found := false
				for _, d := range diags {
					if d.Code == ir.ErrTarget && d.Span == spOp {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected ErrTarget span %s for %s, got %v", spOp, tc.name, diags)
				}
			})
		}
	})

	t.Run("variant_field_reserved_ident_rejected", func(t *testing.T) {
		spVF := testSpan(55, 11)
		p := ir.NewProgram("bad_vf")
		p.Types = []ir.TypeDecl{{
			Name: "Msg", Export: true,
			Body: ir.TChoice("Msg",
				ir.VariantDecl{Name: "Bad", Tag: 1, Fields: []ir.FieldDecl{{Name: "__proto__", Type: ir.TInt64(), Span: spVF}}, Span: testSpan(54, 1)},
			),
			Span: testSpan(53, 1),
		}}
		rep, diags := caps.Admit(p, caps.TargetJSESM)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected ErrTarget on reserved variant_field, got %v", diags)
		}
		if d := diags.Primary(); d == nil || d.Span != spVF {
			t.Fatalf("expected primary span %s, got %+v", spVF, d)
		}
	})

	t.Run("otp_channel_select_and_cast_float64_rejected", func(t *testing.T) {
		spCast := testSpan(88, 6)
		pFloat := ir.NewProgram("otp_cast_flt")
		pFloat.Profile.AllowFloat64 = true
		pFloat.Functions = []ir.FuncDecl{{
			Name: "castf", Export: true, Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind:  ir.ExprCast,
				Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 1.25, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: spCast},
				Type:  ir.TInt64(), Span: testSpan(88, 1),
			},
			Span: testSpan(87, 1),
		}}
		rep, diags := caps.Admit(pFloat, caps.TargetErlangOTP)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected Float64 cast rejected on erlang_otp, got %v", diags)
		}
		found := false
		for _, d := range diags {
			if d.Code == ir.ErrTarget && d.Span == spCast {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected ErrTarget at cast float span %s, got %v", spCast, diags)
		}

		spChan := testSpan(99, 4)
		pChan := ir.NewProgram("otp_chan_sel")
		chT := &ir.Type{Kind: ir.TypeChannel, Elem: ir.TInt64(), Span: spChan}
		pChan.Types = []ir.TypeDecl{{Name: "Ch", Body: chT, Span: spChan}}
		repC, diagsC := caps.Admit(pChan, caps.TargetErlangOTP)
		if repC.Admitted || !diagsC.HasCode(ir.ErrTarget) {
			t.Fatalf("expected TypeChannel rejected on erlang_otp, got %v", diagsC)
		}
	})
}
