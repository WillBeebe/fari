package syntax

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestIsFari4(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"exact", "fari 4\n", true},
		{"leading_comments_and_blanks", "\n  # header comment\n\t# another\n  fari 4  # inline\n", true},
		{"crlf", "\r\n# comment\r\nfari 4\r\n", true},
		{"no_newline", "fari 4", true},
		{"fari_1", "fari 1\n", false},
		{"fari_2", "fari 2\n", false},
		{"fari_3", "fari 3\n", false},
		{"fari_40", "fari 40\n", false},
		{"fari_4_extra", "fari 4 extra\n", false},
		{"empty", "", false},
		{"only_comments", "# just a comment\n", false},
		{"legacy_without_header", "a <say><00>\n", false},
		{"nul_byte", "fari 4\x00\n", false},
		{"invalid_utf8", string([]byte{0xff, 0xfe, '\n'}) + "fari 4\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsFari4([]byte(tc.src)); got != tc.want {
				t.Fatalf("IsFari4(%q) = %v, want %v", tc.src, got, tc.want)
			}
		})
	}
}

func TestLexContextAwareAnglesAndUnits(t *testing.T) {
	src := `fari 4
type T = Option<Window<Text<32>,16>>
x = <32>
call = a <say> $x
y = map_page::<Task,Bool,32,{}>(rows, f)
z = 500ms + 2s + 1m + 3h + 4d + 10k + 2M + 1G + 4KiB + 8MiB + 1GiB + 25%
`
	sf := spec.NewSourceFile("angles.fari", []byte(src))
	toks, diags := Lex(sf, spec.DefaultProfile())
	if diags.HasErrors() {
		t.Fatalf("unexpected lex diagnostics: %v", diags)
	}

	f := &spec.File{Source: sf, Tokens: toks}
	if got := FormatLossless(f); !bytes.Equal(got, []byte(src)) {
		t.Fatalf("FormatLossless mismatch:\ngot:  %q\nwant: %q", string(got), src)
	}

	var sawGlyph32, sawFrameSay, sawTurbofish bool
	var rangleInType int
	suffixes := map[string]bool{}
	for _, tok := range toks {
		if tok.Kind == spec.TokGlyph && tok.GlyphVal == 32 {
			sawGlyph32 = true
		}
		if tok.Kind == spec.TokFrameKind && tok.Raw == "<say>" {
			sawFrameSay = true
		}
		if tok.Kind == spec.TokTurbofish {
			sawTurbofish = true
		}
		if tok.Kind == spec.TokRAngle && tok.InType {
			rangleInType++
		}
		if tok.Kind == spec.TokInt && tok.Suffix != "" {
			suffixes[tok.Suffix] = true
		}
	}
	if !sawGlyph32 {
		t.Errorf("expected TokGlyph(32) for <32> in expression position")
	}
	if !sawFrameSay {
		t.Errorf("expected TokFrameKind(<say>) after sender")
	}
	if !sawTurbofish {
		t.Errorf("expected TokTurbofish for ::<")
	}
	if rangleInType < 4 {
		t.Errorf("expected at least 4 TokRAngle tokens in type slots (including split >>), got %d", rangleInType)
	}
	for _, want := range []string{"ms", "s", "m", "h", "d", "k", "M", "G", "KiB", "MiB", "GiB", "%"} {
		if !suffixes[want] {
			t.Errorf("missing unit suffix %q", want)
		}
	}
}

// Regression test for dissent item 2: where comparisons (<, <=, >, >=) inside
// type args, glyphs after newlines following TokIdentUpper, effect indices,
// and spaced type args vs uppercase comparisons.
func TestLexAngleRegressions(t *testing.T) {
	t.Run("where_lt_inside_type_arg", func(t *testing.T) {
		src := "fari 4\ntype T = Option<exists N: Nat where N < 32 . Vec<Int,N>>\nx = <32>\ny = a <say> $x\nz = y >= 1\n"
		f, diags := Parse([]byte(src), "where_lt.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		var sawGlyph, sawFrame, sawGtEq bool
		for _, tok := range f.Tokens {
			if tok.Kind == spec.TokGlyph && tok.GlyphVal == 32 {
				sawGlyph = true
			}
			if tok.Kind == spec.TokFrameKind && tok.Raw == "<say>" {
				sawFrame = true
			}
			if tok.Kind == spec.TokGtEq {
				sawGtEq = true
			}
		}
		if !sawGlyph || !sawFrame || !sawGtEq {
			t.Fatalf("expected glyph=%v frame=%v gteq=%v", sawGlyph, sawFrame, sawGtEq)
		}
	})

	t.Run("where_gte_and_gt_inside_type_arg", func(t *testing.T) {
		src := "fari 4\ntype A = Option<exists N: Nat where N >= 1 . Vec<Int,N>>\ntype B = Option<exists N: Nat where N > 0, Data(Vec<Int,N>) . Vec<Int,N>>\nx = <05>\n"
		f, diags := Parse([]byte(src), "where_gte.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if len(f.Decls) != 2 || len(f.Stmts) != 1 {
			t.Fatalf("got %d decls, %d stmts; want 2, 1", len(f.Decls), len(f.Stmts))
		}
		bs, ok := f.Stmts[0].(*spec.BindStmt)
		if !ok {
			t.Fatalf("expected BindStmt, got %T", f.Stmts[0])
		}
		gw, ok := bs.Value.(*spec.GlyphWordExpr)
		if !ok || len(gw.Glyphs) != 1 || gw.Glyphs[0] != 5 {
			t.Fatalf("expected GlyphWordExpr([5]), got %#v", bs.Value)
		}
	})

	t.Run("glyph_after_newline_following_upper", func(t *testing.T) {
		for _, src := range []string{
			"fari 4\ntype A = Int\n<00>\n",
			"fari 4\nx = None\n<00>\n",
		} {
			f, diags := Parse([]byte(src), "glyph_nl.fari", spec.DefaultProfile())
			if diags.HasErrors() {
				t.Fatalf("src=%q: unexpected diagnostics: %v", src, diags)
			}
			found := false
			for _, tok := range f.Tokens {
				if tok.Kind == spec.TokGlyph && tok.GlyphVal == 0 {
					found = true
				}
			}
			if !found {
				t.Fatalf("src=%q: expected TokGlyph(0) after newline", src)
			}
		}
	})

	t.Run("effect_index_and_tight_eq", func(t *testing.T) {
		src := "fari 4\ntype Box<T: Data>=Option<T>\ntype F = Option<Fn() -> Unit ! {send<C>, record<S>}>\nx = map_page::<Task, {send<C>}>(rows)\ny = <12>\n"
		f, diags := Parse([]byte(src), "eff_idx.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		found := false
		for _, tok := range f.Tokens {
			if tok.Kind == spec.TokGlyph && tok.GlyphVal == 12 {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected TokGlyph(12) after nested effect-row angles")
		}
	})

	t.Run("spaced_type_args_vs_upper_comparison", func(t *testing.T) {
		src := "fari 4\ntype T = Option < Vec<Int, 4> >\nx = Trivial < Complex\ny = <07>\n"
		f, diags := Parse([]byte(src), "spaced.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		bs, ok := f.Stmts[0].(*spec.BindStmt)
		if !ok {
			t.Fatalf("expected BindStmt, got %T", f.Stmts[0])
		}
		if bin, ok := bs.Value.(*spec.BinaryExpr); !ok || bin.Op != "<" {
			t.Fatalf("expected BinaryExpr(<), got %#v", bs.Value)
		}
		bs2, ok := f.Stmts[1].(*spec.BindStmt)
		if !ok {
			t.Fatalf("expected BindStmt, got %T", f.Stmts[1])
		}
		if gw, ok := bs2.Value.(*spec.GlyphWordExpr); !ok || len(gw.Glyphs) != 1 || gw.Glyphs[0] != 7 {
			t.Fatalf("expected GlyphWordExpr([7]), got %#v", bs2.Value)
		}
	})
}

func TestIdentLengthLimit(t *testing.T) {
	ok64 := strings.Repeat("a", 64)
	bad65 := strings.Repeat("a", 65)

	_, diags := Parse([]byte("fari 4\n"+ok64+" = 1\n"), "ok64.fari", spec.DefaultProfile())
	if diags.HasErrors() {
		t.Fatalf("64-char ident should succeed, got: %v", diags)
	}

	_, diags = Parse([]byte("fari 4\n"+bad65+" = 1\n"), "bad65.fari", spec.DefaultProfile())
	if !diags.HasCode(spec.ErrLimit) {
		t.Fatalf("65-char ident should fail with F4-LIMIT, got: %v", diags)
	}
}

func TestParseCapsAndErrors(t *testing.T) {
	t.Run("nul_byte", func(t *testing.T) {
		_, diags := Parse([]byte("fari 4\n\x00"), "nul.fari", spec.DefaultProfile())
		if !diags.HasCode(spec.ErrSyntax) {
			t.Fatalf("expected F4-SYNTAX for NUL byte, got: %v", diags)
		}
	})

	t.Run("invalid_utf8", func(t *testing.T) {
		_, diags := Parse([]byte("fari 4\n\xff"), "utf8.fari", spec.DefaultProfile())
		if !diags.HasCode(spec.ErrSyntax) {
			t.Fatalf("expected F4-SYNTAX for invalid UTF-8, got: %v", diags)
		}
	})

	t.Run("byte_cap", func(t *testing.T) {
		prof := spec.DefaultProfile()
		prof.Wire.SourceBytes = 10
		_, diags := Parse([]byte("fari 4\nx = 1234567890\n"), "bytes.fari", prof)
		if !diags.HasCode(spec.ErrLimit) {
			t.Fatalf("expected F4-LIMIT for byte cap, got: %v", diags)
		}
	})

	t.Run("token_cap", func(t *testing.T) {
		prof := spec.DefaultProfile()
		prof.MaxTokensPerFile = 5
		_, diags := Parse([]byte("fari 4\nx = 1 + 2 + 3 + 4\n"), "toks.fari", prof)
		if !diags.HasCode(spec.ErrLimit) {
			t.Fatalf("expected F4-LIMIT for token cap, got: %v", diags)
		}
	})

	t.Run("nesting_cap_expr", func(t *testing.T) {
		prof := spec.DefaultProfile()
		prof.MaxParseNesting = 6
		src := "fari 4\nx = ((((((((1))))))))\n"
		_, diags := Parse([]byte(src), "nest.fari", prof)
		if !diags.HasCode(spec.ErrLimit) {
			t.Fatalf("expected F4-LIMIT for nesting cap, got: %v", diags)
		}
	})

	// Regression test for dissent item 6: no nil-pointer panic on nesting exhaustion
	// in parseNatExpr, parseStaticArg, record types, or unary ops.
	t.Run("nesting_cap_nat_and_static_arg_no_panic", func(t *testing.T) {
		inputs := []string{
			"fari 4\ntype T = Vec<Int, ((((((((1)))))))) + 1>\n",
			"fari 4\ntype T = Vec<Int, ((((((((1)))))))) * 2>\n",
			"fari 4\ntype T = Vec<Int, 1 + 2 + 3 + ((((((4))))))>\n",
			"fari 4\ntype T = Option<{a: {b: {c: {d: {e: {f: Int}}}}}}>\n",
			"fari 4\nx = not not not not not not not true\n",
		}
		for depth := 1; depth <= 8; depth++ {
			prof := spec.DefaultProfile()
			prof.MaxParseNesting = depth
			for _, src := range inputs {
				_, diags := Parse([]byte(src), "nest_nat.fari", prof)
				if !diags.HasCode(spec.ErrLimit) {
					t.Fatalf("depth=%d src=%q: expected F4-LIMIT, got: %v", depth, src, diags)
				}
			}
		}
	})

	t.Run("decl_cap", func(t *testing.T) {
		prof := spec.DefaultProfile()
		prof.MaxDecls = 2
		src := "fari 4\ntype A = Int\ntype B = Int\ntype C = Int\n"
		_, diags := Parse([]byte(src), "decls.fari", prof)
		if !diags.HasCode(spec.ErrLimit) {
			t.Fatalf("expected F4-LIMIT for decl cap, got: %v", diags)
		}
	})

	t.Run("malformed_syntax", func(t *testing.T) {
		_, diags := Parse([]byte("fari 4\ntype bad_lower = Int\n"), "bad.fari", spec.DefaultProfile())
		if !diags.HasCode(spec.ErrSyntax) {
			t.Fatalf("expected F4-SYNTAX for lowercase type name, got: %v", diags)
		}
	})

	// Regression test for dissent item 7: reject trailing tokens on `fari 4` header.
	t.Run("header_trailing_token", func(t *testing.T) {
		for _, src := range []string{"fari 4 extra\n", "fari 4; type A = Int\n"} {
			_, diags := Parse([]byte(src), "hdr.fari", spec.DefaultProfile())
			if !diags.HasCode(spec.ErrSyntax) {
				t.Fatalf("src=%q: expected F4-SYNTAX for trailing header token, got: %v", src, diags)
			}
		}
		// Trailing comment is still valid.
		if _, diags := Parse([]byte("fari 4 # ok\n"), "hdr_ok.fari", spec.DefaultProfile()); diags.HasErrors() {
			t.Fatalf("unexpected error on header comment: %v", diags)
		}
	})
}

// Regression tests for dissent items 3, 4, 5, and 7.
func TestParserRegressions(t *testing.T) {
	t.Run("percent_of", func(t *testing.T) {
		src := "fari 4\na = p percent of y\nb = 10% of y\nc = (p + 5) percent of (y * 2)\n"
		f, diags := Parse([]byte(src), "pct.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if len(f.Stmts) != 3 {
			t.Fatalf("expected 3 stmts, got %d", len(f.Stmts))
		}
		for i, st := range f.Stmts {
			bs := st.(*spec.BindStmt)
			bin, ok := bs.Value.(*spec.BinaryExpr)
			if !ok || bin.Op != "percent_of" {
				t.Fatalf("stmt %d: expected percent_of BinaryExpr, got %#v", i, bs.Value)
			}
		}
		canon := FormatCanonical(f)
		if !strings.Contains(canon, "a = p percent of y") || !strings.Contains(canon, "b = 10% of y") {
			t.Fatalf("unexpected canonical output:\n%s", canon)
		}
		if _, d2 := Parse([]byte(canon), "pct.canon.fari", spec.DefaultProfile()); d2.HasErrors() {
			t.Fatalf("canonical failed to re-parse: %v\n%s", d2, canon)
		}
	})

	t.Run("closures_all_forms", func(t *testing.T) {
		src := `fari 4
f1 = fn(x: Int) -> x + 1
f2 = fn(x: Int) -> Int -> x + 1
f3 = fn(x: Int) -> Int ! {io} -> x + 1
f4 = fn(x: Int) -> Int
    return x + 1
end
f5 = once(t: Ticket) -> Unit ! {send<C>}
    return ()
end
f6 = fn(x: Int) -> None
refrain wrap() -> Int
    g1 = fn(x: Int) -> None
    g2 = fn(y: Int) -> Int
        return y
    end
    return match g1
        Some(v) if v > 0 -> v
        _ -> 1
    end
end
`
		f, diags := Parse([]byte(src), "closures.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if len(f.Stmts) != 6 || len(f.Decls) != 1 {
			t.Fatalf("got %d stmts, %d decls; want 6, 1", len(f.Stmts), len(f.Decls))
		}
		c1 := f.Stmts[0].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		if c1.Ret != nil || c1.Body == nil {
			t.Fatalf("f1: expected shorthand closure, got %#v", c1)
		}
		c2 := f.Stmts[1].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		if c2.Ret == nil || c2.Body == nil {
			t.Fatalf("f2: expected Ret+Body closure, got %#v", c2)
		}
		c3 := f.Stmts[2].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		if c3.Ret == nil || c3.Effects == nil || c3.Body == nil {
			t.Fatalf("f3: expected Ret+Effects+Body closure, got %#v", c3)
		}
		c4 := f.Stmts[3].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		if c4.Ret == nil || len(c4.Stmts) != 1 {
			t.Fatalf("f4: expected Ret+block closure, got %#v", c4)
		}
		c5 := f.Stmts[4].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		if !c5.Once || c5.Ret == nil || c5.Effects == nil || len(c5.Effects.Items) != 1 || c5.Effects.Items[0].Kind != "send" || c5.Effects.Items[0].Index != "C" || len(c5.Stmts) != 1 {
			t.Fatalf("f5: unexpected once closure %#v", c5)
		}
		c6 := f.Stmts[5].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		if c6.Ret != nil || c6.Body == nil {
			t.Fatalf("f6: expected shorthand closure returning None, got %#v", c6)
		}
		ref := f.Decls[0].(*spec.RefrainDecl)
		g1 := ref.Body[0].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		g2 := ref.Body[1].(*spec.BindStmt).Value.(*spec.ClosureExpr)
		if g1.Ret != nil || g1.Body == nil {
			t.Fatalf("g1 inside refrain: expected shorthand None, got %#v", g1)
		}
		if g2.Ret == nil || len(g2.Stmts) != 1 {
			t.Fatalf("g2 inside refrain: expected block closure, got %#v", g2)
		}
	})

	t.Run("protocol_ref_without_payload_and_missing_to", func(t *testing.T) {
		okSrc := "fari 4\nprotocol Q roles a b\n    Asked a -> b which @ask Done\n    terminal Done\nend\n"
		f, diags := Parse([]byte(okSrc), "proto_ok.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		pd := f.Decls[0].(*spec.ProtocolDecl)
		if len(pd.Transitions) != 1 {
			t.Fatalf("expected 1 transition, got %d", len(pd.Transitions))
		}
		tr := pd.Transitions[0]
		if tr.Payload != nil || tr.RefName != "ask" || tr.To != "Done" {
			t.Fatalf("unexpected transition: %#v", tr)
		}

		for _, badSrc := range []string{
			"fari 4\nprotocol Q roles a b\n    Idle a -> b say Text<32>\n    terminal Done\nend\n",
			"fari 4\nprotocol Q roles a b\n    Idle a -> b say\n    terminal Done\nend\n",
			"fari 4\nprotocol Q roles a b\n    Asked a -> b which @ask\n    terminal Done\nend\n",
		} {
			_, diags := Parse([]byte(badSrc), "proto_bad.fari", spec.DefaultProfile())
			if !diags.HasCode(spec.ErrSyntax) {
				t.Fatalf("expected F4-SYNTAX for missing target state in:\n%s", badSrc)
			}
		}
	})

	t.Run("multiline_if_expr_scope_in_qualified_types_frame_postfix_bindings", func(t *testing.T) {
		src := `fari 4
import "std/core" as core
type A = core.TaskId
type B = Option<core.TaskId>
type C = Option<(Text<32>)>
type D = Vec<Int, (N + 1) * 2>
refrain test(x: Int) -> Int
    v = if x > 0
        x + 1
    else
        0
    end
    scope S by issuer in
        _ = v
        (p, q) = (1, 2)
        m1 = a <say> encode(x) @r
        m2 = a <say> msg.body @r
    end
    return v
end
`
		f, diags := Parse([]byte(src), "edge.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		ta := f.Decls[1].(*spec.TypeDecl).Body.(*spec.NamedTypeExpr)
		if ta.Module != "core" || ta.Name != "TaskId" {
			t.Fatalf("expected core.TaskId, got %#v", ta)
		}
		tb := f.Decls[2].(*spec.TypeDecl).Body.(*spec.NamedTypeExpr)
		inner := tb.Args[0].Type.(*spec.NamedTypeExpr)
		if inner.Module != "core" || inner.Name != "TaskId" {
			t.Fatalf("expected Option<core.TaskId>, got %#v", inner)
		}
		ref := f.Decls[5].(*spec.RefrainDecl)
		if _, ok := ref.Body[0].(*spec.BindStmt).Value.(*spec.IfExpr); !ok {
			t.Fatalf("expected multi-line IfExpr, got %T", ref.Body[0].(*spec.BindStmt).Value)
		}
		sc := ref.Body[1].(*spec.ScopeStmt)
		if _, ok := sc.Body[0].(*spec.BindStmt).Pattern.(*spec.WildPat); !ok {
			t.Fatalf("expected WildPat for _ = v")
		}
		if tp, ok := sc.Body[1].(*spec.BindStmt).Pattern.(*spec.TuplePat); !ok || len(tp.Elems) != 2 {
			t.Fatalf("expected 2-elem TuplePat for (p, q) = (1, 2)")
		}
		m1 := sc.Body[2].(*spec.FrameStmt)
		if _, ok := m1.Payload.(*spec.CallExpr); !ok || m1.Ref != "r" {
			t.Fatalf("expected CallExpr payload and @r, got %#v", m1)
		}
		m2 := sc.Body[3].(*spec.FrameStmt)
		if _, ok := m2.Payload.(*spec.FieldAccessExpr); !ok || m2.Ref != "r" {
			t.Fatalf("expected FieldAccessExpr payload and @r, got %#v", m2)
		}

		// Missing `=` after `x : T` must report F4-SYNTAX.
		_, badDiags := Parse([]byte("fari 4\nx : Int\n"), "missing_eq.fari", spec.DefaultProfile())
		if !badDiags.HasCode(spec.ErrSyntax) {
			t.Fatalf("expected F4-SYNTAX for `x : Int` missing `=`, got: %v", badDiags)
		}
	})
}

// Regression test for dissent item 1: FormatCanonical covers all Stmt/Expr/Type
// forms without `# <stmt>` placeholders or dropped expressions, preserves
// precedence parentheses, includes State<Protocol> in ExistsTypeExpr, and is idempotent.
func TestFormatCanonicalCompletenessAndPrecedence(t *testing.T) {
	src := `fari 4
type Ex = exists S: State<Consult> . Endpoint<C,S>
type NatP = Vec<Int, (N + 1) * 2>
refrain all_forms(x: Int) -> Int
    repeat loop1 3
        break loop1
    end
    encore 2
        serve ok x
    recourse as err
        fail failed err
    end
    recourse as e Timeout
        recourse "backoff"
    end
    using h = open_writer()
        recourse "retry later"
    end
    scope S by issuer
        open pkg as (N, v)
            y = try move v
        end
    end
    f1 = fn(a: Int) -> a + 1
    f2 = fn(a: Int) -> Int
        return a * 2
    end
    f3 = once(a: Int) -> Int ! {send<C>} -> a
    pk = pack(4, xs)
    op = open pkg as (N, v) in len(v)
    pr = previous alice
    p1 = (1 + 2) * 3
    p2 = 10 - (3 - 1)
    p3 = not (a and b)
    p4 = p percent of y
    return p1
end
`
	f, diags := Parse([]byte(src), "canon_all.fari", spec.DefaultProfile())
	if diags.HasErrors() {
		t.Fatalf("Parse failed: %v", diags)
	}
	canon := FormatCanonical(f)
	if strings.Contains(canon, "# <stmt>") {
		t.Fatalf("FormatCanonical emitted placeholder comment:\n%s", canon)
	}
	for _, want := range []string{
		"exists S: State<Consult> . Endpoint<C,S>",
		"Vec<Int,(N + 1) * 2>",
		"repeat loop1 3",
		"encore 2",
		"recourse as err",
		"recourse as e Timeout",
		`recourse "backoff"`,
		"using h = open_writer()",
		"scope S by issuer",
		"open pkg as (N, v)",
		"f1 = fn(a: Int) -> a + 1",
		"f2 = fn(a: Int) -> Int\n",
		"f3 = once(a: Int) -> Int ! {send<C>} -> a",
		"pk = pack(4, xs)",
		"op = open pkg as (N, v) in len(v)",
		"pr = previous alice",
		"p1 = (1 + 2) * 3",
		"p2 = 10 - (3 - 1)",
		"p3 = not (a and b)",
		"p4 = p percent of y",
	} {
		if !strings.Contains(canon, want) {
			t.Errorf("FormatCanonical missing %q in:\n%s", want, canon)
		}
	}

	// Re-parse canonical output and verify statement count preserved and idempotent.
	f2, diags2 := Parse([]byte(canon), "canon_all.2.fari", spec.DefaultProfile())
	if diags2.HasErrors() {
		t.Fatalf("FormatCanonical failed to re-parse: %v\n%s", diags2, canon)
	}
	r1 := f.Decls[2].(*spec.RefrainDecl)
	r2 := f2.Decls[2].(*spec.RefrainDecl)
	if len(r1.Body) != len(r2.Body) {
		t.Fatalf("statement count changed across FormatCanonical: %d -> %d", len(r1.Body), len(r2.Body))
	}
	if canon2 := FormatCanonical(f2); canon2 != canon {
		t.Fatalf("FormatCanonical is not idempotent:\n--- 1 ---\n%s\n--- 2 ---\n%s", canon, canon2)
	}
}

func TestParseChapters01To08Programs(t *testing.T) {
	programs := []struct {
		name string
		src  string
	}{
		{
			name: "ch01_motif_echo",
			src: `fari 4
input motif : Word<64,1,5> = <00><16><31><47><63>
call = a <say> $motif
answer = b <echo> $call @call
expect answer == call
`,
		},
		{
			name: "ch01_types_records_choices_gadt",
			src: `fari 4
# Chapter 01 types
opaque TaskId = Bytes<16,16> derives Data, Eq

choice Status
    Ready
    Blocked(reason: Ascii<1,192>)
    Done
end

record Task
    id     : TaskId
    status : Status
end

refrain needs_help(task: Task) -> Bool
    return match task.status
        Ready      -> false
        Blocked(_) -> true
        Done       -> false
    end
end

refrain identity_of<R: Row>(row: {id: TaskId, ..R}) -> TaskId
    return row.id
end

refrain twice<T: Type>(x: T) -> (T,T) where Copy(T)
    return (x,x)
end

refrain map_page<A: Data, B: Data, N: Nat, E: Effects>(
    xs: Window<A,N>, f: Fn(A) -> B ! E
) -> Window<B,N> ! E
    return map(xs, f)
end

choice Request<T: Data>
    StatusOf(TaskId) returns Request<Status>
    IsReady(TaskId)  returns Request<Bool>
end

refrain answer<T: Data>(r: Request<T>, task: Task) -> Option<T>
    return match r
        StatusOf(id) -> if id == task.id then Some(task.status) else None
        IsReady(id)  -> if id == task.id then Some(is_ready(task.status)) else None
    end
end
`,
		},
		{
			name: "ch05_conversation_and_protocol",
			src: `fari 4
opening = a <part><00><16>
whole = a <end><63> @opening
q = b <which> @whole
explanation = a <clarify> $whole @q
heard = b <echo> $explanation @explanation
expect heard == whole

protocol Consult<Q: Data, A: Data> roles caller worker
    Idle    caller -> worker   say    Q                     Asked
    Asked   worker -> caller   refer  Result<A,Refusal> @ask Done
    Asked   deadline                                      Expired
    terminal Done Expired
end
`,
		},
		{
			name: "ch08_model_guide",
			src: `fari 4

choice Role
    Implement
    Design
    Plan
    Research
    Review
end

choice Tier
    Unspecified
    Trivial
    Standard
    Complex
    Critical
end

record Work
    role      : Role
    tier      : Tier
    read_only : Bool
end

type Score = Range<0,100>
opaque Line = Utf8<1,1024> derives Data

choice Advice
    Recommend(score: Score, brief: Line)
    Decline(reason: Line)
end

decision assignment(w: Work) -> Advice ! {}
    return match w.role | w.tier | w.read_only
        Design    | _       | _     -> Recommend(90, line("Define the constraint and its test."))
        Implement | _       | true  -> Recommend(50, line("Inspect and report."))
        Implement | Trivial | false -> Recommend(25, line("Keep the edit local."))
        Implement | _       | false -> Recommend(50, line("Protect the invariant."))
        Plan      | _       | _     -> Recommend(50, line("Test the riskiest assumption."))
        Research  | _       | _     -> Recommend(50, line("Compare the evidence."))
        Review    | _       | _     -> Recommend(50, line("Find a counterexample."))
    end
end
`,
		},
		{
			name: "advanced_forms_actors_pools_stmts",
			src: `fari 4
import "std/core" as core

pool workers threads 4

phrases alerts
    "urgent"
    "blocked"
end

actor worker serial pool workers count 2
    when say msg
        return msg
    end
end

type Secret = Text<32> @ Alice
type Bounded = exists N: Nat where N <= 32 . Vec<Int,N>

refrain demo(x: Int) -> Int ! {io} depth 4
    repeat loop1 3
        break loop1
    end
    encore 2
        serve ok x
    recourse as err
        fail failed err
    end
    using h = open_writer()
        recourse "retry later"
    end
    scope S by issuer
        open pkg as (N, v)
            y = try move v
        end
    end
    z = 10% of x prefer 0
    return z
end
`,
		},
	}

	for _, tc := range programs {
		t.Run(tc.name, func(t *testing.T) {
			f, diags := Parse([]byte(tc.src), tc.name+".fari", spec.DefaultProfile())
			if diags.HasErrors() {
				t.Fatalf("Parse(%s) failed: %v", tc.name, diags)
			}
			if got := FormatLossless(f); !bytes.Equal(got, []byte(tc.src)) {
				t.Fatalf("FormatLossless(%s) not byte-identical:\ngot:\n%s\nwant:\n%s", tc.name, string(got), tc.src)
			}
			canon := FormatCanonical(f)
			if !strings.HasPrefix(canon, "fari 4\n") {
				t.Fatalf("FormatCanonical(%s) missing fari 4 header", tc.name)
			}
			if strings.Contains(canon, "# <stmt>") {
				t.Fatalf("FormatCanonical(%s) contains placeholder comment:\n%s", tc.name, canon)
			}
			f2, diags2 := Parse([]byte(canon), tc.name+".canon.fari", spec.DefaultProfile())
			if diags2.HasErrors() {
				t.Fatalf("FormatCanonical(%s) failed to re-parse:\n%s\nerr: %v", tc.name, canon, diags2)
			}
			if len(f.Decls) != len(f2.Decls) || len(f.Stmts) != len(f2.Stmts) {
				t.Fatalf("FormatCanonical(%s) changed top-level counts: (%d,%d) -> (%d,%d)",
					tc.name, len(f.Decls), len(f.Stmts), len(f2.Decls), len(f2.Stmts))
			}
		})
	}
}

func TestPhase3a4LexerLinearSpacedAngleScan(t *testing.T) {
	t.Run("linear_scaling_20k_spaced_angles", func(t *testing.T) {
		prof := spec.DefaultProfile()
		prof.MaxTokensPerFile = 200000
		prof.Wire.SourceBytes = 1 << 20

		// 20,000 repeated `A < ` on one line would trigger O(N^2) ~1.6e9 byte rescans
		// without line-level precomputation. Both unclosed and closed forms must stay fast.
		for _, tc := range []struct {
			name   string
			suffix string
		}{
			{"unclosed", "B\n"},
			{"trailing_rangle", "B" + strings.Repeat(" >", 50) + "\n"},
		} {
			src := "fari 4\nx = " + strings.Repeat("A < ", 20000) + tc.suffix
			sf := spec.NewSourceFile("linear_"+tc.name+".fari", []byte(src))
			start := time.Now()
			toks, diags := Lex(sf, prof)
			elapsed := time.Since(start)
			if diags.HasErrors() {
				t.Fatalf("%s: unexpected lex diagnostics: %v", tc.name, diags)
			}
			if len(toks) < 40000 {
				t.Fatalf("%s: expected >40k tokens, got %d", tc.name, len(toks))
			}
			if elapsed > 2*time.Second {
				t.Fatalf("%s: lexing 20k spaced '<' took %v (expected linear time <2s)", tc.name, elapsed)
			}
		}
	})

	t.Run("spaced_angle_strings_and_keywords_edge_cases", func(t *testing.T) {
		src := `fari 4
type T = Option < Vec < Int , 4 > >
a = f("x > y") + A < B
b = if A < B and C < D then 1 else 0
`
		f, diags := Parse([]byte(src), "edge_spaced.fari", spec.DefaultProfile())
		if diags.HasErrors() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if len(f.Decls) != 1 || len(f.Stmts) != 2 {
			t.Fatalf("expected 1 decl and 2 stmts, got %d, %d", len(f.Decls), len(f.Stmts))
		}
		if bin, ok := f.Stmts[0].(*spec.BindStmt).Value.(*spec.BinaryExpr); !ok || bin.Op != "<" {
			t.Fatalf("expected BinaryExpr(<) for f(\"x > y\") + A < B, got %#v", f.Stmts[0].(*spec.BindStmt).Value)
		}
	})
}
