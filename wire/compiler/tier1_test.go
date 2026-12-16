package compiler

import (
	"bytes"
	"go/parser"
	"go/token"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func TestFari2ReservedKeywordsMatchSpec(t *testing.T) {
	data, err := os.ReadFile("../../docs/fari2.md")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile("(?m)^- \\*\\*Reserved keywords \\(94, under `fari 2` only\\):\\*\\* (.+)$")
	m := re.FindSubmatch(data)
	if m == nil {
		t.Fatal("could not locate reserved keywords line in docs/fari2.md")
	}
	tokRe := regexp.MustCompile("`([a-z_]+)`")
	matches := tokRe.FindAllSubmatch(m[1], -1)
	specSet := make(map[string]bool, len(matches))
	for _, sm := range matches {
		specSet[string(sm[1])] = true
	}
	if len(specSet) != 94 || len(fari2Reserved) != 94 {
		t.Fatalf("keyword count mismatch: spec=%d code=%d", len(specSet), len(fari2Reserved))
	}
	for k := range specSet {
		if !fari2Reserved[k] {
			t.Errorf("missing reserved keyword %q", k)
		}
		// Spot-check that every reserved keyword is rejected as input, set, receipt, bind, and match target.
		for _, src := range []string{
			"fari 2\ninput " + k + " 1\nx = a <say> \"ok\"\n",
			"fari 2\nset " + k + " \"a\"\nx = a <say> \"ok\"\n",
			"fari 2\n" + k + " = a <say> \"ok\"\n",
			"fari 2\n" + k + " = 1\nx = a <say> \"ok\"\n",
		} {
			if _, err := Compile([]byte(src)); err == nil {
				t.Errorf("fari 2 accepted reserved keyword %q in %q", k, src)
			}
		}
	}
	for k := range fari2Reserved {
		if !specSet[k] {
			t.Errorf("extra reserved keyword %q", k)
		}
	}
}

func TestEncodeUint64Vectors(t *testing.T) {
	for _, tc := range []struct {
		n    uint64
		want []uint16
	}{
		{0, []uint16{0}},
		{1, []uint16{1}},
		{3, []uint16{3}},
		{15, []uint16{15}},
		{16, []uint16{1, 0}},
		{255, []uint16{15, 15}},
		{6667, []uint16{1, 10, 0, 11}},
		{10000, []uint16{2, 7, 1, 0}},
		{math.MaxUint64, []uint16{15, 15, 15, 15, 15, 15, 15, 15, 15, 15, 15, 15, 15, 15, 15, 15}},
	} {
		if got := encodeUint64(tc.n); !slices.Equal(got, tc.want) {
			t.Errorf("encodeUint64(%d) = %v, want %v", tc.n, got, tc.want)
		}
	}
}

func TestFari2Tier1Errors(t *testing.T) {
	const okFrame = "z = a <say> \"ok\"\n"
	cases := []struct {
		name string
		src  string
		want string
	}{
		// fari 1 must reject every Tier 1 form.
		{"f1_named_input", "fari 1\ninput paths 3\n" + okFrame, "default"},
		{"f1_set", "fari 1\nset s \"a\"\n" + okFrame, "line 2"},
		{"f1_phrases", "fari 1\nphrases p \"a, b\"\n" + okFrame, "line 2"},
		{"f1_local_bind", "fari 1\nn = 3\n" + okFrame, "line 2"},
		{"f1_ordered_cmp", "fari 1\n" + okFrame + "if z < z\nexpect z == z\nend\n", "line 3"},
		{"f1_and", "fari 1\n" + okFrame + "if z == z and z == z\nexpect z == z\nend\n", "line 3"},
		{"f1_or", "fari 1\n" + okFrame + "if z == z or z == z\nexpect z == z\nend\n", "line 3"},
		{"f1_not", "fari 1\n" + okFrame + "if not z == z\nexpect z == z\nend\n", "line 3"},
		{"f1_empty", "fari 1\n" + okFrame + "if empty z\nexpect z == z\nend\n", "line 3"},
		{"f1_match", "fari 1\n" + okFrame + "match z\n_ -> rest\nend\n", "line 3"},
		{"f1_fail", "fari 1\nfail \"no\"\n" + okFrame, "line 2"},
		{"f1_because", "fari 1\n" + okFrame + "expect z == z because \"why\"\n", "line 3"},
		{"f1_rest", "fari 1\n" + okFrame + "if z == z\nrest\nend\n", "line 4"},

		// Declaration order & named inputs (§5.1, §5.2).
		{"input_after_body", "fari 2\n" + okFrame + "input x 1\n", "immediately after"},
		{"input_after_set", "fari 2\nset s \"a\"\ninput x 1\n" + okFrame, "immediately after"},
		{"input_after_memory", "fari 2\nmemory m\ncodec gorilla\nretain 4\npersist\nend\ninput x 1\n" + okFrame, "immediately after"},
		{"set_after_body", "fari 2\n" + okFrame + "set s \"a\"\n", "before body"},
		{"phrases_after_body", "fari 2\n" + okFrame + "phrases p \"a\"\n", "before body"},
		{"mix_unnamed_then_named", "fari 2\ninput <00>\ninput x 1\n" + okFrame, "mix"},
		{"mix_named_then_unnamed", "fari 2\ninput x 1\ninput <00>\n" + okFrame, "mix"},
		{"dup_unnamed_input", "fari 2\ninput <00>\ninput <01>\n" + okFrame, "duplicate"},
		{"dup_named_input", "fari 2\ninput x 1\ninput x 2\n" + okFrame, "duplicate"},
		{"input_missing_default", "fari 2\ninput x\n" + okFrame, "default"},
		{"input_bare", "fari 2\ninput\n" + okFrame, "default"},
		{"input_trailing", "fari 2\ninput x 1 2\n" + okFrame, "trailing"},
		{"input_empty_glyph", "fari 2\ninput x <>\n" + okFrame, "symbol"},
		{"input_bad_glyph", "fari 2\ninput x <16>\n" + okFrame, "symbol"},
		{"input_glyph_over_4096", "fari 2\ninput x " + strings.Repeat("<01>", limits.V1.InputSymbols+1) + "\n" + okFrame, "4096"},
		{"input_str_over_2048", "fari 2\ninput x \"" + strings.Repeat("a", limits.V1.LiteralBytes+1) + "\"\n" + okFrame, "2048"},
		{"input_str_unterminated", "fari 2\ninput x \"abc\n" + okFrame, "unterminated"},
		{"input_str_non_ascii", "fari 2\ninput x \"☃\"\n" + okFrame, "printable ASCII"},
		{"input_str_tab", "fari 2\ninput x \"a\tb\"\n" + okFrame, "printable ASCII"},
		{"input_upper_name", "fari 2\ninput Foo 1\n" + okFrame, "invalid name"},
		{"input_pascal_collision", "fari 2\ninput a_b 1\ninput a__b 2\n" + okFrame, "collides"},
		{"input_pascal_collision2", "fari 2\ninput a1 1\ninput a_1 2\n" + okFrame, "collides"},
		{"input_in_actor", "fari 2\ninput x 1\nspawn ada\n", "messages instead of input"},
		{"set_in_actor", "fari 2\nset s \"a\"\nspawn ada\n", "actor programs"},
		{"memory_reserved", "fari 2\nmemory match\ncodec gorilla\nretain 4\npersist\nend\n" + okFrame, "expected memory NAME"},
		{"memory_collides_input", "fari 2\ninput mem 1\nmemory mem\ncodec gorilla\nretain 4\npersist\nend\n" + okFrame, "expected memory NAME"},
		{"loop_binding_reserved", "fari 2\nmemory mem\ncodec gorilla\nretain 4\npersist\nend\nfor match obs in mem last 2\n" + okFrame + "end\n", "loop binding"},

		// Decimal numbers (§5.3) & Tier 2 unit literals rejected.
		{"num_leading_zero", "fari 2\ninput x 01\n" + okFrame, "leading zero"},
		{"num_double_zero", "fari 2\ninput x 00\n" + okFrame, "leading zero"},
		{"num_negative", "fari 2\ninput x 1\nexpect x > -1\n" + okFrame, "signed"},
		{"num_positive_sign", "fari 2\ninput x 1\nexpect x == +1\n" + okFrame, "signed"},
		{"num_float", "fari 2\ninput x 3.5\n" + okFrame, "invalid decimal"},
		{"num_underscore", "fari 2\ninput x 1_000\n" + okFrame, "invalid decimal"},
		{"num_overflow", "fari 2\ninput x 18446744073709551616\n" + okFrame, "uint64"},
		{"num_unit_duration_tier2", "fari 2\ninput x 90s\n" + okFrame, "invalid decimal"},
		{"num_unit_percent_tier2", "fari 2\ninput x 4%\n" + okFrame, "invalid decimal"},

		// Comparisons & compile-time kinds (§5.4).
		{"cmp_undefined", "fari 2\nexpect nope == 1\n" + okFrame, "unknown payload"},
		{"cmp_plain_vs_text_eq", "fari 2\ninput n 3\nexpect n == \"3\"\n" + okFrame, "cannot compare"},
		{"cmp_plain_vs_text_lt", "fari 2\ninput n 3\ninput s \"a\"\nexpect n < s\n" + okFrame, "text"},
		{"cmp_text_vs_text_lt", "fari 2\ninput s \"a\"\nexpect s < \"b\"\n" + okFrame, "text"},
		{"cmp_bare_word_cond", "fari 2\ninput s \"a\"\nif s\nrest\nend\n" + okFrame, "comparison"},
		{"cmp_provisional", "fari 2\np = a <part><01>\nif p == <01>\nrest\nend\ne = a <end><02> @p\n", "provisional"},
		{"cmp_cancelled", "fari 2\np = a <part><01>\nc = a <cancel> @p\nif c == <01>\nrest\nend\n" + okFrame, "cancelled"},
		{"cmp_bare_legacy_mismatch", "fari 2\ninput n 3\ninput s \"a\"\nif n == s\nrest\nend\n" + okFrame, "cannot compare"},
		{"cmp_unclosed_paren", "fari 2\ninput n 3\nif (n == 3\nrest\nend\n" + okFrame, "')'"},
		{"cmp_dangling_and", "fari 2\ninput n 3\nif n == 3 and\nrest\nend\n" + okFrame, "expected"},

		// Pure local bindings (§5.5).
		{"bind_shadow", "fari 2\nx = 1\nx = 2\n" + okFrame, "duplicate"},
		{"bind_shadow_input", "fari 2\ninput x 1\nx = 2\n" + okFrame, "duplicate"},
		{"bind_shadow_in_if", "fari 2\nx = 1\nif x == 1\nx = 2\nend\n" + okFrame, "duplicate"},
		{"bind_cite_at", "fari 2\nx = \"hi\"\ny = b <echo> @x\n", "unknown receipt"},
		{"bind_serve_direct", "fari 2\nx = \"hi\"\nserve /x $x\n" + okFrame, "nonempty verified receipt"},
		{"bind_empty_say", "fari 2\nx = \"\"\ny = a <say> $x\n", "empty utterance"},
		{"bind_collides_set", "fari 2\nset s \"a\"\ns = \"a\"\n" + okFrame, "duplicate"},
		{"bind_missing_rhs", "fari 2\nx =\n" + okFrame, "expected expression"},
		{"bind_tier2_plus", "fari 2\nx = 1 plus 2\n" + okFrame, "unexpected"},
		{"bind_tier2_recourse", "fari 2\nx = \"a\" recourse \"b\"\n" + okFrame, "unexpected"},
		{"bind_tier2_send", "fari 2\nx = send a to b <say> \"hi\"\n", "unexpected"},
		{"bind_cond_rhs", "fari 2\ninput a 1\nx = a < 3\n" + okFrame, "unexpected"},

		// Sets and phrases (§5.6).
		{"set_empty", "fari 2\nset s \"\"\n" + okFrame, "at least one word"},
		{"set_spaces", "fari 2\nset s \"   \"\n" + okFrame, "at least one word"},
		{"phrases_empty", "fari 2\nphrases p \"\"\n" + okFrame, "at least one phrase"},
		{"phrases_empty_mid", "fari 2\nphrases p \"a, , b\"\n" + okFrame, "empty entry"},
		{"phrases_empty_trail", "fari 2\nphrases p \"a,\"\n" + okFrame, "empty entry"},
		{"phrases_empty_lead", "fari 2\nphrases p \",a\"\n" + okFrame, "empty entry"},
		{"set_over_2048", "fari 2\nset s \"" + strings.Repeat("a", limits.V1.LiteralBytes+1) + "\"\n" + okFrame, "2048"},
		{"set_dup", "fari 2\nset s \"a\"\nset s \"b\"\n" + okFrame, "duplicate"},
		{"set_dup_phrases", "fari 2\nset s \"a\"\nphrases s \"b\"\n" + okFrame, "duplicate"},
		{"set_unknown", "fari 2\ninput s \"a\"\nexpect s in nope\n" + okFrame, "unknown set"},
		{"any_in_phrases", "fari 2\ninput s \"a\"\nphrases p \"a b\"\nexpect any s in p\n" + okFrame, "requires a set"},
		{"set_test_numeric", "fari 2\ninput n 3\nset s \"3\"\nexpect n in s\n" + okFrame, "cannot inspect"},
		{"any_test_numeric", "fari 2\ninput n 3\nset s \"3\"\nexpect any n in s\n" + okFrame, "cannot inspect"},
		{"starts_test_numeric", "fari 2\ninput n 3\nset s \"3\"\nexpect n starts s\n" + okFrame, "cannot inspect"},
		{"contains_test_numeric", "fari 2\ninput n 3\nset s \"3\"\nexpect n contains s\n" + okFrame, "cannot inspect"},
		{"set_tier2_all", "fari 2\ninput s \"a\"\nset w \"a\"\nexpect all s in w\n" + okFrame, "unexpected"},
		{"set_tier2_none", "fari 2\ninput s \"a\"\nset w \"a\"\nexpect none s in w\n" + okFrame, "unexpected"},
		{"set_tier2_ends", "fari 2\ninput s \"a\"\nset w \"a\"\nexpect s ends w\n" + okFrame, "unexpected"},

		// match (§5.7).
		{"match_missing_end", "fari 2\ninput x 1\ny = match x\n_ -> 1\n", "missing end"},
		{"match_zero_rows", "fari 2\ninput x 1\ny = match x\nend\n" + okFrame, "at least one row"},
		{"match_stmt_zero_rows", "fari 2\ninput x 1\nmatch x\nend\n" + okFrame, "at least one row"},
		{"match_no_cols", "fari 2\ny = match\n_ -> 1\nend\n" + okFrame, "at least one column"},
		{"match_empty_col", "fari 2\ninput x 1\ny = match x |\n_ | _ -> 1\nend\n" + okFrame, "empty column"},
		{"match_missing_arrow", "fari 2\ninput x 1\ny = match x\n_ 1\nend\n" + okFrame, "->"},
		{"match_cell_count", "fari 2\ninput x 1\ninput y 2\nr = match x | y\n_ -> 1\nend\n" + okFrame, "expected 2"},
		{"match_stmt_no_wild", "fari 2\ninput x 1\nmatch x\n1 -> rest\nend\n" + okFrame, "all wildcards"},
		{"match_no_wild_row", "fari 2\ninput x 1\nr = match x\n1 -> \"a\"\nend\n" + okFrame, "all wildcards"},
		{"match_partial_wild", "fari 2\ninput x 1\ninput y 2\nr = match x | y\n_ | 2 -> \"a\"\nend\n" + okFrame, "all wildcards"},
		{"match_unreachable", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\n1 -> \"b\"\nend\n" + okFrame, "unreachable"},
		{"match_bind_rest", "fari 2\ninput x 1\nr = match x\n_ -> rest\nend\n" + okFrame, "rest"},
		{"match_cell_kind_mismatch", "fari 2\ninput x 1\nr = match x\n\"a\" -> \"b\"\n_ -> \"c\"\nend\n" + okFrame, "cannot compare"},
		{"match_row_rhs_kind_mismatch", "fari 2\ninput x 1\nr = match x\n1 -> \"a\"\n_ -> 2\nend\n" + okFrame, "incompatible kinds"},
		{"match_dup_target", "fari 2\ninput x 1\nx = match x\n_ -> 1\nend\n" + okFrame, "duplicate"},
		{"match_stmt_open_part", "fari 2\ninput x 1\nmatch x\n1 -> p = a <part><01>\n_ -> rest\nend\n" + okFrame, "finish streams inside match"},
		{"match_stmt_before_part", "fari 2\ninput x 1\np = a <part><01>\nmatch x\n_ -> rest\nend\ne = a <end><02> @p\n", "finish streams before match"},
		{"match_stmt_block_rhs", "fari 2\ninput x 1\nmatch x\n_ -> if x == 1\nend\n" + okFrame, "simple statement"},
		{"match_stmt_scope_leak", "fari 2\ninput x 1\nmatch x\n_ -> local = a <say> \"hi\"\nend\nserve /l $local\n", "unknown payload"},
		{"match_any_phrases", "fari 2\ninput s \"a\"\nphrases p \"a b\"\nr = match s\nany in p -> 1\n_ -> 2\nend\n" + okFrame, "requires a set"},
		{"match_not_any", "fari 2\ninput s \"a\"\nset w \"a\"\nr = match s\nnot any in w -> 1\n_ -> 2\nend\n" + okFrame, "unexpected"},
		{"match_tier2_between", "fari 2\ninput x 1\nr = match x\nbetween 1 and 2 -> 1\n_ -> 2\nend\n" + okFrame, "expected"},
		{"match_tier2_recourse", "fari 2\ninput x 1\nr = match x\n_ -> 1\nrecourse -> 2\nend\n" + okFrame, "recourse"},
		{"match_exceeds_branches", "fari 2\ninput x 1\n" + strings.Repeat("match x\n_ -> rest\nend\n", limits.V1.StreamIfs+1) + okFrame, "96 if"},
		{"match_exceeds_work", "fari 2\ninput x 1\nrepeat 2000\nmatch x\n1 -> rest\n_ -> rest\nend\nend\n" + okFrame, "expanded work"},

		// fail, because, rest (§5.8, §6.1, §6.6).
		{"fail_missing_msg", "fari 2\nfail\n" + okFrame, "message"},
		{"fail_tier2_unless", "fari 2\ninput x 1\nfail \"no\" unless x == 1\n" + okFrame, "unexpected"},
		{"expect_because_missing", "fari 2\ninput x 1\nexpect x == 1 because\n" + okFrame, "because"},
		{"expect_because_dup", "fari 2\ninput x 1\nexpect x == 1 because \"a\" because \"b\"\n" + okFrame, "duplicate"},
		{"if_because_rejected", "fari 2\ninput x 1\nif x == 1 because \"a\"\nrest\nend\n" + okFrame, "unexpected"},
		{"rest_with_arg", "fari 2\nrest 1\n" + okFrame, "no arguments"},
		{"rest_no_send", "fari 2\nrest\n", "at least one frame"},
		{"only_bind_no_send", "fari 2\nx = 1\n", "at least one frame"},
	}
	for _, tc := range cases {
		if tc.want == "" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("wanted error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestFari2MatchBranchAccountingAndEquivalence(t *testing.T) {
	// A single match with 120 rows counts as 1 branch point (well under StreamIfs = 96).
	var b strings.Builder
	b.WriteString("fari 2\ninput n 0\nx = match n\n")
	for i := range 120 {
		b.WriteString("    " + string(rune('0'+i%10)) + " -> \"v\"\n")
	}
	b.WriteString("    _ -> \"d\"\nend\na1 = a <say> $x\nserve /x $a1\n")
	if _, err := Compile([]byte(b.String())); err != nil {
		t.Fatalf("120-row match failed: %v", err)
	}

	// match_stmt with optional clarify on an outer question: OR-join must match exact-path oracle.
	for _, tc := range []struct {
		name string
		src  string
	}{
		{
			"optional_clarify_then_double",
			`fari 2
x = a <say><01>
q = b <which> @x
match x
    <01> -> c1 = a <clarify><02> @q
    _    -> rest
end
c2 = a <clarify><03> @q
`,
		},
		{
			"disjoint_questions_ok",
			`fari 2
x = a <say><01>
q1 = b <which> @x
q2 = b <which> @x
match x
    <01> -> c1 = a <clarify><02> @q1
    _    -> rest
end
c2 = a <clarify><03> @q2
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertMergeMatchesExact(t, tc.name, []byte(tc.src))
		})
	}
}

func TestFari2LibraryRouteCollisionsAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
	}{
		{"last", "fari 2\nx = a <say> \"ok\"\nserve /last $x\n", "reserved result field"},
		{"routes", "fari 2\nx = a <say> \"ok\"\nserve /routes $x\n", "reserved result field"},
		{"ruling", "fari 2\nx = a <say> \"ok\"\nserve /ruling $x\n", "reserved result field"},
		{"value", "fari 2\nx = a <say> \"ok\"\nserve /value $x\n", "reserved result field"},
		{"reason", "fari 2\nx = a <say> \"ok\"\nserve /reason $x\n", "reserved result field"},
		{"recourse", "fari 2\nx = a <say> \"ok\"\nserve /recourse $x\n", "reserved result field"},
		{"dup_pascal", "fari 2\nx = a <say> \"ok\"\nserve /a_b $x\nserve /a__b $x\n", "collides"},
		{"missing_route", "fari 2\nx = a <say> \"ok\"\nserve /a $x\n", "no serve instruction"},
		{"memory_rejected", "fari 2\nmemory m\ncodec gorilla\nretain 4\npersist\nend\nx = a <say> \"ok\"\n", "unsupported operation"},
		{"match_stmt_remember", "fari 2\nx = a <say> \"ok\"\nmatch x\n_ -> remember $x $x 0.5\nend\n", "unsupported operation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt := GoLibraryOptions{Package: "p"}
			if tc.name == "missing_route" {
				opt.Route = "/nope"
			}
			if _, err := CompileGoLibrary([]byte(tc.src), opt); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("wanted %q, got %v", tc.want, err)
			}
		})
	}
}

func assertStdlibOnly(t *testing.T, name string, src []byte) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v\n%s", name, err, src)
	}
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if strings.Contains(path, ".") {
			t.Errorf("%s imports non-stdlib package %q", name, path)
		}
	}
}

func TestFari2GoLibraryEndToEnd(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "policy"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(rel string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, rel), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", []byte("module example.org/fari2test\n\ngo 1.26.0\n"))

	gen := func(file, fn, route, source string) {
		t.Helper()
		opt := GoLibraryOptions{Package: "policy", Function: fn, Route: route}
		out, err := CompileGoLibrary([]byte(source), opt)
		if err != nil {
			t.Fatalf("compile %s: %v", file, err)
		}
		if !bytes.HasPrefix(out, []byte("// Code generated by faric from Fari source 2. DO NOT EDIT.\n")) {
			t.Fatalf("%s missing Fari source 2 banner", file)
		}
		again, err := CompileGoLibrary([]byte(source), opt)
		if err != nil || !bytes.Equal(out, again) {
			t.Fatalf("non-deterministic output for %s: %v", file, err)
		}
		assertStdlibOnly(t, file, out)
		write("policy/"+file, out)
	}

	// Both committed example programs compiled into the SAME Go package (verifies no helper collisions).
	pinSrc, err := os.ReadFile("../../examples/fari2/member_pin.fari")
	if err != nil {
		t.Fatal(err)
	}
	tierSrc, err := os.ReadFile("../../examples/fari2/task_tier.fari")
	if err != nil {
		t.Fatal(err)
	}
	gen("member_pin.go", "DecidePin", "", string(pinSrc))
	gen("member_pin_route.go", "DecidePinRoute", "/pin", string(pinSrc))
	gen("task_tier.go", "ClassifyTask", "", string(tierSrc))
	gen("task_tier_route.go", "ClassifyTaskRoute", "/tier", string(tierSrc))

	// Rich Tier 1 feature test program: comparisons, short-circuit, _ non-decode, set tests,
	// match_stmt (with serve, rest, fail, break), sibling bindings, because, dynamic fail,
	// part+cancel, part+end, multi-segment/hyphenated/root routes.
	gen("features.go", "CheckFeatures", "", `fari 2
input num       0
input raw       <00>
input flag      <00>
input word      "alpha"
input reason    "bad"

set words "alpha beta alpha"
phrases multi "hello world, foo bar, hello world"

if flag == <00> and raw < 5
    rest
else
    if flag == <01> or raw in words
        rest
    end
end

# Sibling if/else reuse of local binding name must compile cleanly.
if flag == <01>
    note = "branch_a"
    expect note == "branch_a"
else
    note = "branch_b"
    expect note == "branch_b"
end

expect (num) <= 18446744073709551615 because reason
expect num >= 0 because "always true"

tag = match word | num | raw
    "die"           | _    | _    -> fail reason
    "because"       | _    | _    -> "kw_str"
    in words        | 0    | _    -> "zero_word"
    in multi        | > 10 | _    -> "big_phrase"
    starts multi    | < 10 | _    -> "start_phrase"
    contains multi  | >= 1 | _    -> "has_phrase"
    any in words    | <= 5 | _    -> "any_word"
    empty           | _    | _    -> "empty_word"
    not empty       | _    | <15> -> "raw_fifteen"
    not == "skip"   | != 7 | _    -> "not_skip_7"
    _               | _    | _    -> "fallback"
end

p1 = a <part> "ab"
c1 = a <cancel> @p1
p2 = a <part> "ok"
e2 = a <end> "!" @p2

ans = a <say> $tag
serve /my_tag $ans
serve /nested/path $e2
serve /with-dash $e2
serve / $e2

repeat 3
    match word
        "stop" -> break
        _      -> break
    end
end

match word
    "fail_stmt" -> fail "stmt boom"
    _           -> rest
end
`)

	// Program with no named inputs (keeps input []uint16 up to 4096 + extended Result struct).
	gen("unnamed.go", "Unnamed", "", `fari 2
input <04><01>
x = a <say> $input
serve /echo $x
`)

	// Minimal numeric-only named input (must not have unused "errors" import).
	gen("numonly.go", "NumOnly", "", `fari 2
input count_val 7
x = a <say> $count_val
`)

	// match_stmt containing serve and frame send rows.
	gen("matchstmt.go", "MatchServe", "", `fari 2
input sel "a"
sa = a <say> "one"
sb = a <say> "two"
match sel
    "a" -> serve /picked $sa
    "b" -> tmp = a <say> "side"
    _   -> serve /picked $sb
end
`)

	// Empty dynamic say & dynamic echo -> serve rejection at runtime.
	gen("emptysay.go", "EmptySay", "", `fari 2
input text_in ""
x = a <say> $text_in
serve /out $x
`)
	gen("emptyecho.go", "EmptyEcho", "", `fari 2
input text_in ""
seed = a <say> "s"
e = b <echo> $text_in @seed
serve /out $e
`)

	// Precedence: not > and > or, plus parentheses.
	gen("prec.go", "LogicPrec", "/ok", `fari 2
input a_flag <00>
input b_flag <00>
input c_flag <00>
if not a_flag == <01> and b_flag == <01> or c_flag == <01>
    r = a <say> "yes"
    serve /ok $r
else
    r = a <say> "no"
    serve /ok $r
end
`)

	// Match with cell checking numeric & set decoding when _ does not skip it.
	gen("matchdecode.go", "MatchDecode", "/out", `fari 2
input raw <00>
set w "ok"
res = match raw
    <00> -> "nil"
    < 10 -> "small"
    _    -> "other"
end
a1 = a <say> $res
serve /out $a1
`)
	gen("matchsetdecode.go", "MatchSetDecode", "/out", `fari 2
input raw <04><01>
set w "A"
res = match raw
    in w -> "hit"
    _    -> "miss"
end
a1 = a <say> $res
serve /out $a1
`)

	write("use_test.go", []byte(`package use_test

import (
	"math"
	"slices"
	"strings"
	"testing"

	"example.org/fari2test/policy"
)

func TestMemberPinExample(t *testing.T) {
	def := policy.DefaultDecidePinInput()
	if !slices.Equal(def.Strict, []uint16{0}) || !slices.Equal(def.Spill, []uint16{0}) || !slices.Equal(def.Explicit, []uint16{0}) {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	// Verify all 8 truth-table rows.
	for _, s := range []uint16{0, 1} {
		for _, sp := range []uint16{0, 1} {
			for _, ex := range []uint16{0, 1} {
				in := policy.DecidePinInput{Strict: []uint16{s}, Spill: []uint16{sp}, Explicit: []uint16{ex}}
				res, err := policy.DecidePin(in)
				rStr, rErr := policy.DecidePinRoute(policy.DecidePinRouteInput(in))
				if s == 1 && sp == 1 {
					if err == nil || !strings.Contains(err.Error(), "mutually exclusive") || rErr == nil {
						t.Fatalf("(%d,%d,%d): expected conflict, got %v / %v", s, sp, ex, err, rErr)
					}
					continue
				}
				want := "soft"
				if ex == 0 {
					want = "none"
				} else if s == 1 || sp == 0 {
					want = "strict"
				}
				if err != nil || rErr != nil || res.Pin != want || res.Routes["/pin"] != want || rStr != want {
					t.Fatalf("(%d,%d,%d): got res=%+v err=%v route=%q rErr=%v, want %q", s, sp, ex, res, err, rStr, rErr, want)
				}
				// Verify §5.9 extended result fields are present and zero-valued in Tier 1.
				if res.Ruling != "" || res.Value != "" || res.Reason != "" || res.Recourse != nil || len(res.Last) == 0 {
					t.Fatalf("unexpected extended result fields: %+v", res)
				}
			}
		}
	}
	// nil glyph field falls back to default (0 -> "none").
	res, err := policy.DecidePin(policy.DecidePinInput{})
	if err != nil || res.Pin != "none" {
		t.Fatalf("nil glyph default: %+v %v", res, err)
	}
	// Invalid glyph inputs (> 4096, symbol > 15).
	if _, err := policy.DecidePin(policy.DecidePinInput{Strict: make([]uint16, 4097)}); err == nil {
		t.Fatal("accepted > 4096 glyph input")
	}
	if _, err := policy.DecidePin(policy.DecidePinInput{Strict: []uint16{16}}); err == nil {
		t.Fatal("accepted glyph symbol 16")
	}
}

func TestTaskTierExample(t *testing.T) {
	def := policy.DefaultClassifyTaskInput()
	if got, err := policy.ClassifyTask(def); err != nil || got.Tier != "standard" {
		t.Fatalf("default: %+v %v", got, err)
	}
	// Both empty fails expect with because reason.
	if _, err := policy.ClassifyTask(policy.ClassifyTaskInput{}); err == nil || !strings.Contains(err.Error(), "task needs a name or purpose") {
		t.Fatalf("expected because error, got %v", err)
	}
	for _, tc := range []struct {
		in   policy.ClassifyTaskInput
		want string
	}{
		{policy.ClassifyTaskInput{Name: "auth"}, "critical"},
		{policy.ClassifyTaskInput{Name: "Auth"}, "standard"}, // case-sensitive
		{policy.ClassifyTaskInput{Name: "x", Purpose: "fix race condition now"}, "critical"},
		{policy.ClassifyTaskInput{Name: "x", Purpose: "audit billing pipeline"}, "critical"},
		{policy.ClassifyTaskInput{Name: "x", Paths: 10, ReadOnly: []uint16{1}}, "complex"},
		{policy.ClassifyTaskInput{Name: "x", Paths: 4, ReadOnly: []uint16{0}}, "complex"},
		{policy.ClassifyTaskInput{Name: "x", Paths: 4, ReadOnly: []uint16{1}}, "standard"},
		{policy.ClassifyTaskInput{Name: "scout", Purpose: "inspect docs", Paths: 3, ReadOnly: []uint16{1}}, "trivial"},
		{policy.ClassifyTaskInput{Name: "scout", Purpose: "inspect docs", Paths: 3, ReadOnly: []uint16{0}}, "standard"},
		{policy.ClassifyTaskInput{Name: "list_files", Purpose: "summarize repo", Paths: 2, ReadOnly: []uint16{1}}, "trivial"},
		{policy.ClassifyTaskInput{Name: "list_files", Purpose: "edit repo", Paths: 2, ReadOnly: []uint16{1}}, "standard"},
		{policy.ClassifyTaskInput{Name: "list_files", Purpose: "breaking change summarize", Paths: 1, ReadOnly: []uint16{1}}, "critical"},
	} {
		got, err := policy.ClassifyTask(tc.in)
		rStr, rErr := policy.ClassifyTaskRoute(policy.ClassifyTaskRouteInput(tc.in))
		if err != nil || rErr != nil || got.Tier != tc.want || rStr != tc.want {
			t.Errorf("%+v: got %q (%v) / %q (%v), want %q", tc.in, got.Tier, err, rStr, rErr, tc.want)
		}
	}
	// String input validation: > 2048 and non-printable ASCII rejected; 2048 accepted.
	if _, err := policy.ClassifyTask(policy.ClassifyTaskInput{Name: strings.Repeat("a", 2049)}); err == nil {
		t.Fatal("accepted 2049-byte string input")
	}
	if _, err := policy.ClassifyTask(policy.ClassifyTaskInput{Name: strings.Repeat("a", 2048)}); err != nil {
		t.Fatalf("rejected 2048-byte string input: %v", err)
	}
	for _, bad := range []string{"a\tb", "a\nb", "a\x7fb", "☃"} {
		if _, err := policy.ClassifyTask(policy.ClassifyTaskInput{Name: bad}); err == nil {
			t.Fatalf("accepted non-printable string %q", bad)
		}
	}
}

func TestFeaturesAndEdgeCases(t *testing.T) {
	// Short-circuit: flag=1 skips raw < 5 (even though raw=<00><01> is non-canonical),
	// AND flag=1 skips raw in words (even though raw=<03> is odd-length)!
	in := policy.DefaultCheckFeaturesInput()
	in.Flag = []uint16{1}
	in.Raw = []uint16{0, 1}
	res, err := policy.CheckFeatures(in)
	if err != nil || res.MyTag != "zero_word" || res.Routes["/nested/path"] != "ok!" || res.Routes["/with-dash"] != "ok!" || res.Routes["/"] != "ok!" {
		t.Fatalf("short-circuit / routes: %+v %v", res, err)
	}
	// When flag=0, raw < 5 executes and fails closed on non-canonical <00><01>.
	in.Flag = []uint16{0}
	if _, err := policy.CheckFeatures(in); err == nil {
		t.Fatal("expected non-canonical uint64 failure")
	}
	// When flag=0 and raw=1 (< 5), and-short-circuit passes, then else does not run.
	in.Raw = []uint16{1}
	in.Num = math.MaxUint64
	in.Word = "hello world"
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "big_phrase" {
		t.Fatalf("MaxUint64 / in multi: %+v %v", res, err)
	}
	in.Num = 2
	in.Word = "foo bar baz"
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "start_phrase" {
		t.Fatalf("starts multi: %+v %v", res, err)
	}
	in.Word = "xx foo bar yy"
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "has_phrase" {
		t.Fatalf("contains multi: %+v %v", res, err)
	}
	in.Word = "gamma beta"
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "any_word" {
		t.Fatalf("any in words: %+v %v", res, err)
	}
	in.Word = ""
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "empty_word" {
		t.Fatalf("empty: %+v %v", res, err)
	}
	in.Word = "skip"
	in.Num = 7
	in.Raw = []uint16{15}
	in.Flag = []uint16{1}
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "raw_fifteen" {
		t.Fatalf("raw_fifteen: %+v %v", res, err)
	}
	in.Raw = []uint16{2}
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "fallback" {
		t.Fatalf("fallback: %+v %v", res, err)
	}
	in.Word = "other"
	in.Num = 8
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "not_skip_7" {
		t.Fatalf("not_skip_7: %+v %v", res, err)
	}
	in.Num = 7
	in.Word = "because"
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "kw_str" {
		t.Fatalf("because string: %+v %v", res, err)
	}
	in.Word = "die"
	in.Reason = "boom!"
	if _, err := policy.CheckFeatures(in); err == nil || err.Error() != "boom!" {
		t.Fatalf("fail reason: %v", err)
	}
	in.Word = "fail_stmt"
	if _, err := policy.CheckFeatures(in); err == nil || err.Error() != "stmt boom" {
		t.Fatalf("fail_stmt: %v", err)
	}
	in.Word = "stop"
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "fallback" {
		t.Fatalf("stop break: %+v %v", res, err)
	}
	// Wildcard _ skips decoding non-canonical raw.
	in.Word = "skip"
	in.Flag = []uint16{1}
	in.Raw = []uint16{0, 0, 1}
	if res, err := policy.CheckFeatures(in); err != nil || res.MyTag != "fallback" {
		t.Fatalf("wildcard skip decode: %+v %v", res, err)
	}
}

func TestUnnamedAndMinimalAndEmptyPayloads(t *testing.T) {
	// Unnamed fari 2 input supports up to 4096 symbols and rejects 4097 and empty.
	res, err := policy.Unnamed(nil)
	if err != nil || res.Echo != "A" || res.Routes["/echo"] != "A" {
		t.Fatalf("unnamed default: %+v %v", res, err)
	}
	big := make([]uint16, 4096)
	for i := 0; i < 4096; i += 2 {
		big[i], big[i+1] = 4, 1 // 'A'
	}
	if res, err := policy.Unnamed(big); err != nil || len(res.Echo) != 2048 {
		t.Fatalf("unnamed 4096: %d %v", len(res.Echo), err)
	}
	if _, err := policy.Unnamed(make([]uint16, 4097)); err == nil {
		t.Fatal("unnamed accepted 4097")
	}
	if _, err := policy.Unnamed([]uint16{}); err == nil {
		t.Fatal("unnamed accepted empty")
	}
	// NumOnly compiled without unused errors import.
	if res, err := policy.NumOnly(policy.DefaultNumOnlyInput()); err != nil || !slices.Equal(res.Last, []uint16{7}) {
		t.Fatalf("numonly: %+v %v", res, err)
	}
	// MatchServe exercises match_stmt serve and frame-send rows.
	if res, err := policy.MatchServe(policy.MatchServeInput{Sel: "a"}); err != nil || res.Picked != "one" {
		t.Fatalf("matchserve a: %+v %v", res, err)
	}
	if res, err := policy.MatchServe(policy.MatchServeInput{Sel: "b"}); err != nil || res.Picked != "" {
		t.Fatalf("matchserve b: %+v %v", res, err)
	}
	if res, err := policy.MatchServe(policy.MatchServeInput{Sel: "z"}); err != nil || res.Picked != "two" {
		t.Fatalf("matchserve z: %+v %v", res, err)
	}
	// Empty dynamic say & echo->serve rejected at runtime.
	if _, err := policy.EmptySay(policy.EmptySayInput{TextIn: ""}); err == nil {
		t.Fatal("EmptySay accepted empty string")
	}
	if res, err := policy.EmptySay(policy.EmptySayInput{TextIn: "hi"}); err != nil || res.Out != "hi" {
		t.Fatalf("EmptySay hi: %+v %v", res, err)
	}
	if _, err := policy.EmptyEcho(policy.EmptyEchoInput{TextIn: ""}); err == nil {
		t.Fatal("EmptyEcho accepted empty string")
	}
}

func TestLogicPrecedenceAndDecodeErrors(t *testing.T) {
	// not a and b or c == ((not a) and b) or c
	for _, a := range []uint16{0, 1} {
		for _, b := range []uint16{0, 1} {
			for _, c := range []uint16{0, 1} {
				want := "no"
				if (a == 0 && b == 1) || c == 1 {
					want = "yes"
				}
				got, err := policy.LogicPrec(policy.LogicPrecInput{AFlag: []uint16{a}, BFlag: []uint16{b}, CFlag: []uint16{c}})
				if err != nil || got != want {
					t.Errorf("(%d,%d,%d): got %q (%v), want %q", a, b, c, got, err, want)
				}
			}
		}
	}
	// MatchDecode: empty, >16 nibbles, leading-zero fail closed on < 10.
	for _, bad := range [][]uint16{{}, {0, 0}, {0, 1}, make([]uint16, 17)} {
		if len(bad) == 17 {
			bad[0] = 1
		}
		if _, err := policy.MatchDecode(policy.MatchDecodeInput{Raw: bad}); err == nil {
			t.Errorf("MatchDecode accepted %v", bad)
		}
	}
	if got, err := policy.MatchDecode(policy.MatchDecodeInput{Raw: []uint16{0}}); err != nil || got != "nil" {
		t.Fatalf("MatchDecode 0: %q %v", got, err)
	}
	if got, err := policy.MatchDecode(policy.MatchDecodeInput{Raw: []uint16{9}}); err != nil || got != "small" {
		t.Fatalf("MatchDecode 9: %q %v", got, err)
	}
	if got, err := policy.MatchDecode(policy.MatchDecodeInput{Raw: []uint16{1, 0}}); err != nil || got != "other" {
		t.Fatalf("MatchDecode 16: %q %v", got, err)
	}
	// MatchSetDecode: odd nibble & non-printable ASCII fail closed.
	for _, bad := range [][]uint16{{4}, {0, 9}, {7, 15}} {
		if _, err := policy.MatchSetDecode(policy.MatchSetDecodeInput{Raw: bad}); err == nil {
			t.Errorf("MatchSetDecode accepted %v", bad)
		}
	}
	if got, err := policy.MatchSetDecode(policy.MatchSetDecodeInput{Raw: []uint16{4, 1}}); err != nil || got != "hit" {
		t.Fatalf("MatchSetDecode A: %q %v", got, err)
	}
}
`))

	cmd := exec.Command("go", "test", "-v", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated fari 2 library tests failed: %v\n%s", err, out)
	}
}

func TestFari2FailAndBecauseInvalidASCII(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "p"), 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/badmsg\n\ngo 1.26.0\n"), 0600)
	f1, err := CompileGoLibrary([]byte("fari 2\ninput msg <03>\nfail msg\nx = a <say> \"ok\"\n"), GoLibraryOptions{Package: "p", Function: "BadFail"})
	if err != nil {
		t.Fatal(err)
	}
	f2, err := CompileGoLibrary([]byte("fari 2\ninput msg <00><01>\ninput n 0\nexpect n == 1 because msg\nx = a <say> \"ok\"\n"), GoLibraryOptions{Package: "p", Function: "BadBecause"})
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "p/f1.go"), f1, 0600)
	os.WriteFile(filepath.Join(dir, "p/f2.go"), f2, 0600)
	os.WriteFile(filepath.Join(dir, "t_test.go"), []byte(`package t_test
import (
	"strings"
	"testing"
	"example.org/badmsg/p"
)
func TestBad(t *testing.T) {
	if _, err := p.BadFail(p.DefaultBadFailInput()); err == nil || err.Error() != "invalid failure message" {
		t.Fatalf("BadFail: %v", err)
	}
	if _, err := p.BadBecause(p.DefaultBadBecauseInput()); err == nil || !strings.Contains(err.Error(), "invalid failure message") {
		t.Fatalf("BadBecause: %v", err)
	}
	if _, err := p.BadBecause(p.BadBecauseInput{Msg: []uint16{4, 1}, N: 0}); err == nil || !strings.Contains(err.Error(), "failed: A") {
		t.Fatalf("BadBecause valid: %v", err)
	}
}
`), 0600)
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("badmsg tests failed: %v\n%s", err, out)
	}
}
