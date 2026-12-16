package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTier2RulingsCompilePositiveAndReplacements(t *testing.T) {
	okFrame := "q = a <say> \"ok\"\nserve /q $q\n"
	cases := []struct {
		name string
		src  string
	}{
		// Positive replacements for the 6 obsolete Tier-1 placeholder rejections removed per #299.
		{"tier1_repl_bind_recourse", "fari 2\nx = \"a\" recourse \"b\"\n" + okFrame},
		{"tier1_repl_set_all", "fari 2\ninput s \"a\"\nset w \"a\"\nexpect all s in w\n" + okFrame},
		{"tier1_repl_set_none", "fari 2\ninput s \"a\"\nset w \"b\"\nexpect none s in w\n" + okFrame},
		{"tier1_repl_set_ends", "fari 2\ninput s \"foo.go\"\nset w \".go\"\nexpect s ends w\n" + okFrame},
		{"tier1_repl_match_recourse", "fari 2\ninput x 1\nr = match x\n_ -> 1\nrecourse -> 2\nend\n" + okFrame},
		{"tier1_repl_fail_unless", "fari 2\ninput x 1\nfail \"no\" unless x == 1\n" + okFrame},

		// Rulings without wire frames (§6.1).
		{"ruling_bare_grant", "fari 2\ngrant\n"},
		{"ruling_empty_value", "fari 2\ngrant \"\"\n"},
		{"ruling_deny_reason", "fari 2\ndeny because \"budget exhausted\"\n"},
		{"ruling_defer_value_reason_unless", "fari 2\ninput ok 0\ndefer \"later\" because \"cooldown\" unless ok == 1\n"},
		{"ruling_escalate_in_match", "fari 2\ninput risk 1\nmatch risk\n1 -> escalate \"critical\" because \"security tag\"\n_ -> grant \"fast\"\nend\n"},

		// serve with unless, recourse ladder with unless.
		{"serve_unless", "fari 2\ninput skip 0\nq = a <say> \"ok\"\nserve /q $q unless skip == 1\n"},
		{"ladder_unless", "fari 2\ninput skip 0\nrecourse \"flash\", \"lite\" unless skip == 1\n"},

		// prefer, best of, tiebreak, list ops.
		{"prefer_multi", "fari 2\ninput a \"\"\ninput b \"x\"\nx = prefer a over b over \"z\"\ngrant x\n"},
		{"prefer_if_unless", "fari 2\ninput f 0\nx = prefer \"a\" over \"b\" if f == 1\ny = prefer \"a\" over \"b\" unless f == 1\ngrant x because y\n"},
		{"best_of_single_and_tiebreak", "fari 2\nx = best of \"only\" : 1 by lowest\ny = best of \"a\" : 5s, \"b\" : 5000ms by highest tiebreak lexical\ngrant x because y\n"},
		{"list_ops_composed", "fari 2\ninput s \"a b c\"\nh = first of after s\nn = count of after s plus 1\nexpect h == \"b\" and n == 3\ngrant h\n"},
		{"match_cells_all_none_ends", "fari 2\ninput s \"a b\"\ninput p \"x.go\"\nset w \"a b c\"\nset e \".go .rs\"\nr = match s | p\nall in w | ends e -> \"ok\"\nnone in w | not ends e -> \"empty\"\n_ | _ -> \"no\"\nend\ngrant r\n"},

		// match_stmt recourse inside a repeat loop with break.
		{"match_stmt_recourse_break", "fari 2\ninput x 1\nrepeat 3\nmatch x\n1 -> break\n_ -> rest\nrecourse as err\nrest\nend\nend\n" + okFrame},

		// Program-tail recourse with `as err`.
		{"tail_recourse", "fari 2\ninput x 0\nexpect x > 0 because \"zero\"\ngrant \"ok\"\nrecourse as err\ndeny because err\nend\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err != nil {
				t.Fatalf("Compile failed: %v", err)
			}
			if _, err := CompileGoLibrary([]byte(tc.src), GoLibraryOptions{Package: "p", Function: "F"}); err != nil {
				t.Fatalf("CompileGoLibrary failed: %v", err)
			}
		})
	}
}

func TestTier2RulingsCompileErrors(t *testing.T) {
	okFrame := "q = a <say> \"ok\"\nserve /q $q\n"
	cases := []struct {
		name string
		src  string
		want string
	}{
		// Rulings, because, unless (§6.1).
		{"because_standalone", "fari 2\nbecause \"hi\"\n" + okFrame, "standalone 'because'"},
		{"unless_standalone", "fari 2\nunless 1 == 1\n" + okFrame, "standalone 'unless'"},
		{"ruling_missing_because_expr", "fari 2\ngrant \"ok\" because\n", "after 'because'"},
		{"ruling_dup_because", "fari 2\ngrant \"ok\" because \"a\" because \"b\"\n", "duplicate"},
		{"ruling_missing_unless_cond", "fari 2\ngrant \"ok\" unless\n", "after 'unless'"},
		{"ruling_dup_unless", "fari 2\ngrant \"ok\" unless 1 == 1 unless 2 == 2\n", "duplicate"},
		{"ruling_invalid_cond", "fari 2\ngrant \"ok\" unless 1\n", "expected comparison"},
		{"fail_unless_missing_cond", "fari 2\nfail \"no\" unless\n" + okFrame, "after 'unless'"},
		{"fail_unless_dup", "fari 2\nfail \"no\" unless 1 == 1 unless 2 == 2\n" + okFrame, "duplicate"},
		{"serve_unless_missing_cond", "fari 2\nq = a <say> \"ok\"\nserve /q $q unless\n", "after 'unless'"},
		{"serve_unless_dup", "fari 2\nq = a <say> \"ok\"\nserve /q $q unless 1 == 1 unless 2 == 2\n", "duplicate"},
		{"serve_unless_in_loop", "fari 2\nq = a <say> \"ok\"\nrepeat 1\nserve /q $q unless 1 == 1\nend\n", "outside a loop"},
		{"unless_on_if", "fari 2\nif 1 == 1 unless 2 == 2\nrest\nend\n" + okFrame, "unexpected"},
		{"unless_on_send", "fari 2\nq = a <say> \"ok\" unless 1 == 1\n", "expected name = a|b"},
		{"unless_on_expect", "fari 2\nexpect 1 == 1 unless 2 == 2\n" + okFrame, "unexpected"},

		// recourse ladder (§6.2).
		{"ladder_empty_item_mid", "fari 2\nrecourse \"a\", , \"b\"\n", "empty item"},
		{"ladder_empty_item_trail", "fari 2\nrecourse \"a\",\n", "empty item"},
		{"ladder_empty_item_lead", "fari 2\nrecourse , \"a\"\n", "empty item"},
		{"ladder_missing_expr_before_unless", "fari 2\nrecourse unless 1 == 1\n", "requires at least one"},
		{"ladder_as_first_in_match", "fari 2\ninput x 1\nmatch x\n_ -> recourse as err\nend\n", "reserved word 'as'"},

		// recourse handler (§6.2).
		{"inline_recourse_missing_fb", "fari 2\nx = 1 recourse\n" + okFrame, "fallback expression"},
		{"inline_recourse_dup", "fari 2\nx = 1 recourse 2 recourse 3\n" + okFrame, "duplicate"},
		{"inline_recourse_kind_mismatch", "fari 2\nx = 1 recourse \"a\"\n" + okFrame, "cannot combine"},
		{"inline_recourse_on_send", "fari 2\nx = a <say> \"hi\" recourse \"no\"\n", "expected name = a|b"},
		{"match_bind_recourse_before_wild", "fari 2\ninput x 1\nr = match x\n1 -> \"a\"\nrecourse -> \"b\"\nend\n" + okFrame, "final wildcard"},
		{"match_bind_recourse_dup", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\nrecourse -> \"b\"\nrecourse -> \"c\"\nend\n" + okFrame, "duplicate recourse"},
		{"match_bind_recourse_after_row", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\nrecourse -> \"b\"\n1 -> \"c\"\nend\n" + okFrame, "unreachable"},
		{"match_bind_recourse_rest", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\nrecourse -> rest\nend\n" + okFrame, "rest"},
		{"match_bind_recourse_kind_mismatch", "fari 2\ninput x 1\nr = match x\n_ -> 1\nrecourse -> \"a\"\nend\n" + okFrame, "incompatible kind"},
		{"match_bind_recourse_reserved_as", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\nrecourse as grant -> \"b\"\nend\n" + okFrame, "reserved"},
		{"match_bind_recourse_dup_as", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\nrecourse as x -> \"b\"\nend\n" + okFrame, "duplicate"},
		{"match_bind_recourse_target_as", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\nrecourse as r -> \"b\"\nend\n" + okFrame, "duplicate"},
		{"match_bind_recourse_missing_arrow", "fari 2\ninput x 1\nr = match x\n_ -> \"a\"\nrecourse\nend\n" + okFrame, "->"},
		{"match_stmt_recourse_empty", "fari 2\ninput x 1\nmatch x\n_ -> rest\nrecourse\nend\n" + okFrame, "empty recourse"},
		{"match_stmt_recourse_else", "fari 2\ninput x 1\nmatch x\n_ -> rest\nrecourse\nrest\nelse\nrest\nend\n" + okFrame, "unexpected \"else\""},
		{"match_stmt_recourse_unclosed_stream", "fari 2\ninput x 1\nmatch x\n_ -> rest\nrecourse\np = a <part><01>\nend\n" + okFrame, "finish streams"},
		{"match_stmt_recourse_dup", "fari 2\ninput x 1\nmatch x\n_ -> rest\nrecourse\nrest\nrecourse\nrest\nend\n" + okFrame, "duplicate recourse"},
		{"match_stmt_recourse_arrow_rejected", "fari 2\ninput x 1\nmatch x\n_ -> rest\nrecourse -> rest\nend\n" + okFrame, "expected 'recourse'"},
		{"tail_recourse_empty", "fari 2\n" + okFrame + "recourse\nend\n", "empty recourse"},
		{"tail_recourse_missing_end", "fari 2\n" + okFrame + "recourse\nrest\n", "missing end"},
		{"tail_recourse_not_last", "fari 2\n" + okFrame + "recourse\nrest\nend\ngrant \"late\"\n", "final block"},
		{"tail_recourse_dup", "fari 2\n" + okFrame + "recourse\nrest\nend\nrecourse\nrest\nend\n", "duplicate program-level recourse"},
		{"tail_recourse_inside_if", "fari 2\nif 1 == 1\nrecourse\nrest\nend\nend\n" + okFrame, "only allowed on match or once at program tail"},
		{"tail_recourse_inside_loop", "fari 2\nrepeat 1\nrecourse\nrest\nend\nend\n" + okFrame, "only allowed on match or once at program tail"},
		{"tail_recourse_unclosed_before", "fari 2\np = a <part><01>\nrecourse\nrest\nend\n", "finish streams before recourse"},
		{"tail_recourse_unclosed_inside", "fari 2\n" + okFrame + "recourse\np = a <part><01>\nend\n", "finish streams inside recourse"},
		{"tail_recourse_dup_as", "fari 2\ninput e \"x\"\n" + okFrame + "recourse as e\nrest\nend\n", "duplicate"},
		{"tail_recourse_no_body_local", "fari 2\nlocal = \"x\"\n" + okFrame + "recourse\ngrant local\nend\n", "unknown payload"},

		// prefer ... over (§6.2).
		{"prefer_missing_over", "fari 2\nx = prefer \"a\"\n" + okFrame, "requires 'over'"},
		{"prefer_three_with_if", "fari 2\nx = prefer \"a\" over \"b\" over \"c\" if 1 == 1\n" + okFrame, "exactly two"},
		{"prefer_three_with_unless", "fari 2\nx = prefer \"a\" over \"b\" over \"c\" unless 1 == 1\n" + okFrame, "exactly two"},
		{"prefer_kind_mismatch", "fari 2\nx = prefer 1s over 2%\n" + okFrame, "cannot combine"},
		{"prefer_text_num_mismatch", "fari 2\nx = prefer \"a\" over 1\n" + okFrame, "cannot combine"},

		// best of / tiebreak (§6.2).
		{"best_missing_of", "fari 2\nx = best \"a\" : 1 by highest\n" + okFrame, "'of'"},
		{"best_zero_cands", "fari 2\nx = best of by highest\n" + okFrame, "at least one candidate"},
		{"best_missing_colon", "fari 2\nx = best of \"a\" 1 by highest\n" + okFrame, "':'"},
		{"best_missing_by", "fari 2\nx = best of \"a\" : 1\n" + okFrame, "'by'"},
		{"best_bad_order", "fari 2\nx = best of \"a\" : 1 by median\n" + okFrame, "highest"},
		{"best_bad_tiebreak", "fari 2\nx = best of \"a\" : 1 by highest tiebreak random\n" + okFrame, "tiebreak"},
		{"best_score_kind_mismatch", "fari 2\nx = best of \"a\" : 1s, \"b\" : 2% by highest\n" + okFrame, "cannot combine"},
		{"best_score_text", "fari 2\nx = best of \"a\" : \"1\" by highest\n" + okFrame, "cannot use text"},
		{"best_cand_kind_mismatch", "fari 2\nx = best of \"a\" : 1, 2 : 2 by highest\n" + okFrame, "cannot combine"},
		{"best_trailing_comma", "fari 2\nx = best of \"a\" : 1, by highest\n" + okFrame, "empty candidate"},
		{"tiebreak_outside_best", "fari 2\ntiebreak first\n" + okFrame, "expected name"},

		// all/none/ends/first of/after/count of (§6.4).
		{"all_on_phrases", "fari 2\ninput s \"a\"\nphrases p \"a b\"\nexpect all s in p\n" + okFrame, "all ... in requires a set"},
		{"none_on_phrases", "fari 2\ninput s \"a\"\nphrases p \"a b\"\nexpect none s in p\n" + okFrame, "none ... in requires a set"},
		{"all_numeric", "fari 2\ninput n 1\nset w \"1\"\nexpect all n in w\n" + okFrame, "cannot inspect"},
		{"none_numeric", "fari 2\ninput n 1\nset w \"1\"\nexpect none n in w\n" + okFrame, "cannot inspect"},
		{"ends_numeric", "fari 2\ninput n 1\nset w \"1\"\nexpect n ends w\n" + okFrame, "cannot inspect"},
		{"ends_unknown", "fari 2\ninput s \"a\"\nexpect s ends nope\n" + okFrame, "unknown set"},
		{"match_not_all", "fari 2\ninput s \"a\"\nset w \"a\"\nr = match s\nnot all in w -> 1\n_ -> 2\nend\n" + okFrame, "unexpected"},
		{"match_not_none", "fari 2\ninput s \"a\"\nset w \"a\"\nr = match s\nnot none in w -> 1\n_ -> 2\nend\n" + okFrame, "unexpected"},
		{"first_missing_of", "fari 2\nx = first \"a b\"\n" + okFrame, "'of'"},
		{"count_missing_of", "fari 2\nx = count \"a b\"\n" + okFrame, "'of'"},
		{"first_numeric", "fari 2\ninput n 5\nx = first of n\n" + okFrame, "cannot inspect"},
		{"after_numeric", "fari 2\ninput n 5\nx = after n\n" + okFrame, "cannot inspect"},
		{"count_numeric", "fari 2\ninput n 5\nx = count of n\n" + okFrame, "cannot inspect"},
		{"first_missing_arg", "fari 2\nx = first of\n" + okFrame, "expected value"},
		{"after_missing_arg", "fari 2\nx = after\n" + okFrame, "expected value"},
		{"count_missing_arg", "fari 2\nx = count of\n" + okFrame, "expected value"},
		{"first_provisional", "fari 2\np = a <part><01>\nx = first of p\ne = a <end><02> @p\n", "provisional"},

		// fari 1 rejects new Tier 2 forms.
		{"fari1_grant", "fari 1\ngrant \"ok\"\n", "expected name"},
		{"fari1_deny", "fari 1\ndeny \"no\"\n", "expected name"},
		{"fari1_defer", "fari 1\ndefer \"later\"\n", "expected name"},
		{"fari1_escalate", "fari 1\nescalate \"hi\"\n", "expected name"},
		{"fari1_recourse", "fari 1\nrecourse \"a\"\n", "expected name"},
		{"fari1_unless", "fari 1\nunless x\n", "expected name"},
		{"fari1_prefer", "fari 1\nx = prefer \"a\" over \"b\"\n", "expected name"},
		{"fari1_best_of", "fari 1\nx = best of \"a\" : 1 by highest\n", "expected name"},
		{"count_extra_arg", "fari 2\ninput s \"a b\"\nx = count of s \"a\"\n" + okFrame, "unexpected"},
		{"ruling_unless_before_because", "fari 2\ngrant \"ok\" unless 1 == 1 because \"late\"\n", "unexpected"},
		{"match_stmt_recourse_missing_end", "fari 2\ninput x 1\nmatch x\n_ -> rest\nrecourse\nrest\n", "missing end"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("wanted error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestTier2RulingsRuntimeBehaviorAndExample(t *testing.T) {
	rulingExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "fari2", "ruling.fari"))
	if err != nil {
		t.Fatalf("read examples/fari2/ruling.fari: %v", err)
	}
	programs := []struct {
		file, fn, src string
	}{
		{"example.go", "EvaluateEligibility", string(rulingExample)},
		{"dup_ruling.go", "DupRuling", `fari 2
input both 0
grant "first" because "r1"
deny "second" unless both == 0
`},
		{"bad_ruling_ascii.go", "BadRulingASCII", `fari 2
input raw <01>
grant raw
`},
		{"ladder_ops.go", "LadderOps", `fari 2
input skip 0
input bad 0
input dyn "mid"
recourse "a", dyn, "a" unless skip == 1
recourse "tail" unless skip == 1
recourse "" unless bad == 0
grant "ok"
`},
		{"ladder_bad_ascii.go", "LadderBadASCII", `fari 2
input raw <00><01>
recourse raw
`},
		{"serve_unless.go", "ServeUnless", `fari 2
input skip 0
q = a <say> "hello"
serve /msg $q unless skip == 1
`},
		{"fail_unless.go", "FailUnless", `fari 2
input ok 0
fail "blocked" unless ok == 1
grant "passed"
`},
		{"prefer_prog.go", "PreferProg", `fari 2
input a ""
input b ""
input c "fallback"
input flag 0
input zero 0
m = prefer a over b over c
all_empty = prefer a over b
if_p = prefer a over "alt" if flag == 1
un_p = prefer "fast" over "slow" unless flag == 1
lazy = prefer 7 over (1 divided by zero)
expect lazy == 7
grant m because if_p
recourse un_p
`},
		{"prefer_empty.go", "PreferEmpty", `fari 2
input a ""
input b ""
e = prefer a over b
if empty e
    grant "empty"
else
    deny "nonempty"
end
`},
		{"prefer_num.go", "PreferNum", `fari 2
input x <05>
input y <09>
p = prefer x over y
if p == 5
    grant "five"
else
    grant "other"
end
`},
		{"best_of.go", "BestOf", `fari 2
input mode "first"
input s1 10
input s2 10
input s3 5
match mode
    "first"   -> grant best of "beta" : s1, "alpha" : s2, "gamma" : s3 by highest tiebreak first
    "last"    -> grant best of "beta" : s1, "alpha" : s2, "gamma" : s3 by highest tiebreak last
    "lexical" -> grant best of "beta" : s1, "alpha" : s2, "gamma" : s3 by highest tiebreak lexical
    "lowest"  -> grant best of "beta" : s1, "alpha" : s2, "gamma" : s3 by lowest tiebreak first
    "fail"    -> grant best of "beta" : s1, "alpha" : s2, "gamma" : s3 by highest tiebreak fail
    _         -> deny "unknown"
end
`},
		{"sets_lists.go", "SetsLists", `fari 2
input s ""
input p ""
set allow "scout lint triage"
set block "secret prod"
set exts ".go .fari"
phrases pexts "_test.go, .md"
a = match s
    all in allow -> "all"
    _ -> "notall"
end
n = match s
    none in block -> "none"
    _ -> "some"
end
e1 = match p
    ends exts -> "yes"
    _ -> "no"
end
e2 = match p
    ends pexts -> "yes"
    _ -> "no"
end
f = first of s
r = after s
c = count of s
if all s in allow
    expect a == "all"
else
    expect a == "notall"
end
if none s in block
    expect n == "none"
else
    expect n == "some"
end
grant a because n
recourse e1, e2
if not empty f
    recourse f
end
if not empty r
    recourse r
end
if c == 0
    recourse "0"
end
if c == 1
    recourse "1"
end
if c == 3
    recourse "3"
end
`},
		{"recourse_handlers.go", "RecourseHandlers", `fari 2
input mode "ok"
input d 0
input raw <01>
match mode
    "inline_div" -> grant "ok" because (prefer "" over "x")
    "mb_fail" -> rest
    "mb_between" -> rest
    "mb_tie" -> rest
    "mb_ascii" -> rest
    "mb_rethrow" -> rest
    "ms_fail" -> rest
    "tail_direct" -> rest
    "tail_direct_expect" -> rest
    "tail_direct_overflow" -> rest
    "tail_fail" -> fail "boom"
    "tail_expect" -> expect d > 0 because "must be positive"
    "tail_overflow" -> x = 18446744073709551615 plus 1
    "tail_underflow" -> x = 0 minus 1
    "tail_noncatch_send" -> y = a <say> $raw
    _ -> grant "ok"
recourse as err
    escalate "match-caught" because err
end
if mode == "inline_div"
    q = (10 divided by d) recourse 99
    expect q == 99
end
if mode == "mb_fail"
    v = match d
        0 -> fail "bad-d"
        _ -> "good"
    recourse as e -> e
    end
    grant v
end
if mode == "mb_between"
    v = match d
        between 10 and 1 -> "hi"
        _ -> "lo"
    recourse as e -> e
    end
    grant v
end
if mode == "mb_tie"
    v = match d
        _ -> best of "a" : 5, "b" : 5 by highest tiebreak fail
    recourse as e -> e
    end
    grant v
end
if mode == "mb_ascii"
    v = match d
        _ -> first of raw
    recourse as e -> e
    end
    grant v
end
if mode == "mb_rethrow"
    v = match d
        0 -> fail "inner"
        _ -> "ok"
    recourse as e -> fail e
    end
    grant v
end
if mode == "tail_direct"
    fail "top-boom"
end
if mode == "tail_direct_expect"
    expect d > 0 because "top-positive"
end
if mode == "tail_direct_overflow"
    z = 18446744073709551615 plus 1
    grant "unreachable"
end
recourse as terr
    deny "tail-caught" because terr
end
`},
		{"tail_no_catch_self.go", "TailNoCatchSelf", `fari 2
input d 0
x = 1 divided by d
grant "ok"
recourse as e
    fail "handler-failed"
end
`},
		{"match_empty_send_noncatch.go", "EmptySendNonCatch", `fari 2
input s ""
match s
    "" -> x = a <say> $s
    _ -> rest
recourse as e
    grant e
end
`},
		{"loop_break_recourse.go", "LoopBreakRecourse", `fari 2
input x 1
repeat 3
    match x
        1 -> break
        _ -> rest
    recourse
        fail "unreachable"
    end
    fail "did-not-break"
end
grant "broke"
`},
		{"inline_recourse_num.go", "InlineRecourseNum", `fari 2
input d 0
v = 10 divided by d recourse 42
if v == 42
    grant "fallback"
else
    grant "div"
end
`},
		{"extra_edges.go", "ExtraEdges", `fari 2
input mode "ok"
input d 0
if mode == "ruling_fail_then_recover"
    grant (1 divided by d)
end
if mode == "unless_lazy"
    grant "first"
    deny (1 divided by d) unless 1 == 1
    recourse "" unless 1 == 1
end
if mode == "best_num_and_ladder"
    n = best of 10 : 1, 20 : 2 by highest
    expect n == 20
    recourse best of "a" : 1, "b" : 2 by highest, "c"
    grant "ok"
end
if mode == "match_recourse_no_self_catch"
    match d
        0 -> fail "m1"
        _ -> rest
    recourse as e
        fail "m2"
    end
end
if mode == "prefer_cond_lazy"
    v = prefer (1 divided by d) over 5 if 1 == 2
    expect v == 5
    grant "ok"
end
recourse as terr
    deny "recovered" because terr
end
`},
	}

	sources := map[string][]byte{}
	for _, p := range programs {
		code, err := CompileGoLibrary([]byte(p.src), GoLibraryOptions{Package: "policy", Function: p.fn})
		if err != nil {
			t.Fatalf("CompileGoLibrary(%s): %v", p.fn, err)
		}
		sources[p.file] = code
	}
	serveRouteCode, err := CompileGoLibrary([]byte("fari 2\ninput skip 0\nq = a <say> \"hello\"\nserve /msg $q unless skip == 1\n"), GoLibraryOptions{Package: "policy", Function: "ServeUnlessRoute", Route: "/msg"})
	if err != nil {
		t.Fatalf("CompileGoLibrary(ServeUnlessRoute): %v", err)
	}
	sources["serve_unless_route.go"] = serveRouteCode

	testSrc := `package policy_test

import (
	"slices"
	"strings"
	"testing"

	"example.org/t2nums/policy"
)

func TestAll(t *testing.T) {
	// 1. Committed examples/fari2/ruling.fari (grant + 3-step ladder, deny, defer, escalate, override).
	in := policy.DefaultEvaluateEligibilityInput()
	res, err := policy.EvaluateEligibility(in)
	if err != nil {
		t.Fatalf("ruling.fari default err: %v", err)
	}
	if res.Ruling != "grant" || res.Value != "flash-lite" || res.Reason != "eligible task matched all checks" {
		t.Fatalf("ruling.fari default: %+v", res)
	}
	if want := []string{"flash-lite", "standard-pool", "human-review"}; !slices.Equal(res.Recourse, want) {
		t.Fatalf("ruling.fari recourse = %v, want %v", res.Recourse, want)
	}
	in2 := policy.DefaultEvaluateEligibilityInput()
	in2.Primary = "pro-next"
	in2.ScoreA = 20
	in2.ScoreB = 20
	res2, err := policy.EvaluateEligibility(in2)
	if err != nil || res2.Value != "flash-lite" { // "flash-lite" < "pro-next" lexically
		t.Fatalf("ruling.fari tiebreak lexical: %+v err=%v", res2, err)
	}
	in3 := policy.DefaultEvaluateEligibilityInput()
	in3.Role = "guest"
	if r, err := policy.EvaluateEligibility(in3); err != nil || r.Ruling != "deny" || r.Recourse != nil {
		t.Fatalf("ruling.fari guest: %+v err=%v", r, err)
	}
	in4 := policy.DefaultEvaluateEligibilityInput()
	in4.Tags = "scout prod"
	if r, err := policy.EvaluateEligibility(in4); err != nil || r.Ruling != "escalate" || r.Value != "security-review" {
		t.Fatalf("ruling.fari prod: %+v err=%v", r, err)
	}
	in4.Override = 1
	if r, err := policy.EvaluateEligibility(in4); err != nil || r.Ruling != "grant" || r.Value != "override-run" {
		t.Fatalf("ruling.fari override: %+v err=%v", r, err)
	}
	in5 := policy.DefaultEvaluateEligibilityInput()
	in5.Budget = 10
	if r, err := policy.EvaluateEligibility(in5); err != nil || r.Ruling != "defer" || r.Value != "queue-later" {
		t.Fatalf("ruling.fari defer: %+v err=%v", r, err)
	}

	// 2. Duplicate ruling & bad ASCII.
	if r, err := policy.DupRuling(policy.DupRulingInput{Both: 0}); err != nil || r.Ruling != "grant" {
		t.Fatalf("DupRuling single: %+v err=%v", r, err)
	}
	if _, err := policy.DupRuling(policy.DupRulingInput{Both: 1}); err == nil || !strings.Contains(err.Error(), "duplicate ruling") {
		t.Fatalf("DupRuling dup: got %v", err)
	}
	if _, err := policy.BadRulingASCII(policy.DefaultBadRulingASCIIInput()); err == nil {
		t.Fatal("BadRulingASCII accepted odd-nibble word")
	}

	// 3. Ladder order, duplicate preservation, unless skip, empty/non-ASCII rejection.
	lr, err := policy.LadderOps(policy.DefaultLadderOpsInput())
	if err != nil || !slices.Equal(lr.Recourse, []string{"a", "mid", "a", "tail"}) {
		t.Fatalf("LadderOps: %+v err=%v", lr, err)
	}
	lrSkip, err := policy.LadderOps(policy.LadderOpsInput{Skip: 1, Dyn: "mid"})
	if err != nil || lrSkip.Recourse != nil {
		t.Fatalf("LadderOps skip: %+v err=%v", lrSkip, err)
	}
	if _, err := policy.LadderOps(policy.LadderOpsInput{Bad: 1, Dyn: "mid"}); err == nil || !strings.Contains(err.Error(), "empty item") {
		t.Fatalf("LadderOps empty: got %v", err)
	}
	if _, err := policy.LadderBadASCII(policy.DefaultLadderBadASCIIInput()); err == nil {
		t.Fatal("LadderBadASCII accepted control byte")
	}

	// 4. serve unless & fail unless.
	if sr, err := policy.ServeUnless(policy.ServeUnlessInput{Skip: 0}); err != nil || sr.Msg != "hello" {
		t.Fatalf("ServeUnless 0: %+v err=%v", sr, err)
	}
	if sr, err := policy.ServeUnless(policy.ServeUnlessInput{Skip: 1}); err != nil || sr.Msg != "" || len(sr.Routes) != 0 {
		t.Fatalf("ServeUnless 1: %+v err=%v", sr, err)
	}
	if _, err := policy.FailUnless(policy.FailUnlessInput{Ok: 0}); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("FailUnless 0: got %v", err)
	}
	if fr, err := policy.FailUnless(policy.FailUnlessInput{Ok: 1}); err != nil || fr.Ruling != "grant" {
		t.Fatalf("FailUnless 1: %+v err=%v", fr, err)
	}

	// 5. prefer ... over (multi-way, empty, if/unless, lazy).
	pr, err := policy.PreferProg(policy.DefaultPreferProgInput())
	if err != nil || pr.Value != "fallback" || pr.Reason != "alt" || !slices.Equal(pr.Recourse, []string{"fast"}) {
		t.Fatalf("PreferProg default: %+v err=%v", pr, err)
	}
	pr1, err := policy.PreferProg(policy.PreferProgInput{A: "", B: "mid", C: "fallback", Flag: 1})
	if err != nil || pr1.Value != "mid" || pr1.Reason != "alt" || !slices.Equal(pr1.Recourse, []string{"slow"}) {
		t.Fatalf("PreferProg flag=1 empty a: %+v err=%v", pr1, err)
	}
	pr2, err := policy.PreferProg(policy.PreferProgInput{A: "top", B: "mid", C: "fallback", Flag: 1})
	if err != nil || pr2.Value != "top" || pr2.Reason != "top" {
		t.Fatalf("PreferProg flag=1 non-empty a: %+v err=%v", pr2, err)
	}
	if pe, err := policy.PreferEmpty(policy.DefaultPreferEmptyInput()); err != nil || pe.Value != "empty" {
		t.Fatalf("PreferEmpty: %+v err=%v", pe, err)
	}
	if pn, err := policy.PreferNum(policy.DefaultPreferNumInput()); err != nil || pn.Value != "five" {
		t.Fatalf("PreferNum: %+v err=%v", pn, err)
	}

	// 6. best of & tiebreak (first, last, lexical, lowest, fail, and beaten tie).
	for _, tc := range []struct {
		mode       string
		s1, s2, s3 uint64
		want       string
		wantErr    bool
	}{
		{"first", 10, 10, 5, "beta", false},
		{"last", 10, 10, 5, "alpha", false},
		{"lexical", 10, 10, 5, "alpha", false},
		{"lowest", 10, 10, 5, "gamma", false},
		{"fail", 10, 10, 5, "", true},
		{"fail", 10, 10, 15, "gamma", false}, // tie beaten by higher candidate
	} {
		br, err := policy.BestOf(policy.BestOfInput{Mode: tc.mode, S1: tc.s1, S2: tc.s2, S3: tc.s3})
		if tc.wantErr {
			if err == nil || !strings.Contains(err.Error(), "tie in best of") {
				t.Fatalf("BestOf %+v: got err=%v", tc, err)
			}
			continue
		}
		if err != nil || br.Value != tc.want {
			t.Fatalf("BestOf %+v: got %q err=%v", tc, br.Value, err)
		}
	}

	// 7. all/none on empty & whitespace, ends (set & phrases), first of, after, count of.
	for _, tc := range []struct {
		s, p   string
		a, n   string
		ladder []string
	}{
		{"", "a.txt", "notall", "none", []string{"no", "no", "0"}},
		{"   ", "foo_test.go", "notall", "none", []string{"yes", "yes", "0"}},
		{"scout", "doc.md", "all", "none", []string{"no", "yes", "scout", "1"}},
		{"  scout   lint  triage ", "x.fari", "all", "none", []string{"yes", "no", "scout", "lint triage", "3"}},
		{"scout prod", "x.go", "notall", "some", []string{"yes", "no", "scout", "prod"}},
	} {
		sl, err := policy.SetsLists(policy.SetsListsInput{S: tc.s, P: tc.p})
		if err != nil || sl.Value != tc.a || sl.Reason != tc.n || !slices.Equal(sl.Recourse, tc.ladder) {
			t.Fatalf("SetsLists(%q,%q): val=%q reason=%q rec=%v err=%v", tc.s, tc.p, sl.Value, sl.Reason, sl.Recourse, err)
		}
	}

	// 8. Recourse handlers: inline, match_bind, match_stmt, tail, self-non-catch, non-catchable send.
	if ir, err := policy.InlineRecourseNum(policy.InlineRecourseNumInput{D: 0}); err != nil || ir.Value != "fallback" {
		t.Fatalf("InlineRecourseNum 0: %+v err=%v", ir, err)
	}
	if ir, err := policy.InlineRecourseNum(policy.InlineRecourseNumInput{D: 2}); err != nil || ir.Value != "div" {
		t.Fatalf("InlineRecourseNum 2: %+v err=%v", ir, err)
	}
	for _, tc := range []struct {
		mode, ruling, val, reasonSub string
	}{
		{"inline_div", "grant", "ok", ""},
		{"mb_fail", "grant", "bad-d", ""},
		{"mb_between", "grant", "invalid between range", ""},
		{"mb_tie", "grant", "tie in best of", ""},
		{"mb_ascii", "grant", "expected printable ASCII", ""},
		{"mb_rethrow", "deny", "tail-caught", "inner"},
		{"tail_direct", "deny", "tail-caught", "top-boom"},
		{"tail_direct_expect", "deny", "tail-caught", "top-positive"},
		{"tail_direct_overflow", "deny", "tail-caught", "overflow"},
		{"tail_fail", "escalate", "match-caught", "boom"},
		{"tail_expect", "escalate", "match-caught", "must be positive"},
		{"tail_overflow", "escalate", "match-caught", "overflow"},
		{"tail_underflow", "escalate", "match-caught", "underflow"},
	} {
		rh, err := policy.RecourseHandlers(policy.RecourseHandlersInput{Mode: tc.mode, D: 0, Raw: []uint16{1}})
		if err != nil || rh.Ruling != tc.ruling || rh.Value != tc.val || (tc.reasonSub != "" && !strings.Contains(rh.Reason, tc.reasonSub)) {
			t.Fatalf("RecourseHandlers(%s): %+v err=%v", tc.mode, rh, err)
		}
	}
	if _, err := policy.TailNoCatchSelf(policy.DefaultTailNoCatchSelfInput()); err == nil || !strings.Contains(err.Error(), "handler-failed") {
		t.Fatalf("TailNoCatchSelf: got %v", err)
	}
	if _, err := policy.EmptySendNonCatch(policy.DefaultEmptySendNonCatchInput()); err == nil || !strings.Contains(err.Error(), "empty utterance") {
		t.Fatalf("EmptySendNonCatch: got %v", err)
	}
	if lb, err := policy.LoopBreakRecourse(policy.DefaultLoopBreakRecourseInput()); err != nil || lb.Value != "broke" {
		t.Fatalf("LoopBreakRecourse: %+v err=%v", lb, err)
	}

	// 9. Extra edge cases: -route with serve unless, ruling decode-before-assign, lazy unless, numeric best of, unparenthesized best of in ladder, match recourse rethrow.
	if v, err := policy.ServeUnlessRoute(policy.ServeUnlessRouteInput{Skip: 0}); err != nil || v != "hello" {
		t.Fatalf("ServeUnlessRoute 0: %q err=%v", v, err)
	}
	if _, err := policy.ServeUnlessRoute(policy.ServeUnlessRouteInput{Skip: 1}); err == nil || !strings.Contains(err.Error(), "missing route /msg") {
		t.Fatalf("ServeUnlessRoute 1: got %v", err)
	}
	if er, err := policy.ExtraEdges(policy.ExtraEdgesInput{Mode: "ruling_fail_then_recover"}); err != nil || er.Ruling != "deny" || er.Value != "recovered" || !strings.Contains(er.Reason, "division by zero") {
		t.Fatalf("ruling_fail_then_recover: %+v err=%v", er, err)
	}
	if er, err := policy.ExtraEdges(policy.ExtraEdgesInput{Mode: "unless_lazy"}); err != nil || er.Ruling != "grant" || er.Value != "first" || er.Recourse != nil {
		t.Fatalf("unless_lazy: %+v err=%v", er, err)
	}
	if er, err := policy.ExtraEdges(policy.ExtraEdgesInput{Mode: "best_num_and_ladder"}); err != nil || er.Ruling != "grant" || !slices.Equal(er.Recourse, []string{"b", "c"}) {
		t.Fatalf("best_num_and_ladder: %+v err=%v", er, err)
	}
	if er, err := policy.ExtraEdges(policy.ExtraEdgesInput{Mode: "match_recourse_no_self_catch"}); err != nil || er.Ruling != "deny" || er.Value != "recovered" || er.Reason != "m2" {
		t.Fatalf("match_recourse_no_self_catch: %+v err=%v", er, err)
	}
	if er, err := policy.ExtraEdges(policy.ExtraEdgesInput{Mode: "prefer_cond_lazy"}); err != nil || er.Ruling != "grant" {
		t.Fatalf("prefer_cond_lazy: %+v err=%v", er, err)
	}
}
`
	runTempGoTest(t, sources, testSrc)
}
