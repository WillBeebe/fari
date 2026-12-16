package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func TestTier2ErgonomicsCompilePositive(t *testing.T) {
	okFrame := "q = a <say> \"ok\"\nserve /q $q\n"
	cases := []struct {
		name string
		src  string
	}{
		// (a) true/false literals, inputs, bindings, frames, serve, rulings, prefer, best of.
		{"bool_lit_send_serve", "fari 2\nx = a <say> true\nserve /ok $x\n"},
		{"bool_false_send_serve", "fari 2\nx = a <say> false\nserve /ok $x\n"},
		{"bool_input_and_bind", "fari 2\ninput flag false\ninput on true\nb = true\nexpect flag == false and on == true and b != flag\nx = a <say> $flag\nserve /ok $x\n"},
		{"bool_match_and_echo", "fari 2\ninput f false\nv = match f\ntrue -> false\nfalse -> true\n_ -> false\nend\ns = a <say> $v\ne = b <echo> $v @s\nserve /ok $e\n"},
		{"bool_prefer_best_recourse", "fari 2\ninput raw <00>\ninput d 0\np = prefer raw over false\nb = best of true : 1, false : 2 by lowest\nr = true recourse false\nexpect b == true and r == true and (p == false or p == true)\nx = a <say> $b\nserve /ok $x\n"},
		{"bool_ruling_and_bare", "fari 2\ninput ok false\nif ok == true\ngrant true because \"yes\"\nelse\ndeny because \"no\"\nend\n"},
		{"bool_part_end_untagged", "fari 2\np = a <part> true\ne = a <end> false @p\nserve /raw $e\n"},
		{"bool_multi_segment_route", "fari 2\nx = a <say> true\nserve /a/b $x\n"},
		{"bool_untagged_cmp", "fari 2\ninput raw <01>\nexpect raw == true and raw != false\ngrant true\n"},
		{"bool_serve_unless", "fari 2\ninput skip false\nx = a <say> false\nserve /ok $x unless skip == true\n"},

		// (b) Named decisions.
		{"decision_single", "fari 2\ndecision only_one\ninput x 1\ngrant true\nend\n"},
		{"decision_named_run", "fari 2\ndecision run\ngrant \"ok\"\nend\n"},
		{"decision_two_shared_and_local", "fari 2\ninput shared_n 1\nset shared_s \"alpha\"\ndecision first_d\ninput x 2\nset loc \"one\"\nif x >= shared_n and \"alpha\" in shared_s and \"one\" in loc\ngrant true\nelse\ndeny false\nend\nend\ndecision second_d\ninput x \"two\"\nset loc \"two\"\nif x in loc\na1 = a <say> \"hit\"\nserve /res $a1\nelse\na1 = a <say> \"miss\"\nserve /res $a1\nend\nend\n"},
		{"decision_with_recourse_tail", "fari 2\ndecision guarded\ninput d 0\nq = 10 divided by d\nexpect q > 0\ngrant \"ok\"\nrecourse as err\ndeny because err\nend\n"},
		{"decision_with_repeat_and_match_recourse", "fari 2\ndecision looped\ninput x 1\nrepeat 2\nmatch x\n1 -> break\n_ -> rest\nrecourse\nrest\nend\nend\ngrant true\nend\n"},
		{"decision_unnamed_input", "fari 2\ninput <01>\ndecision echo_it\nx = a <say> $input\nserve /out $x\nend\n"},
		{"decision_no_input", "fari 2\ndecision always\ngrant \"yes\"\nend\n"},

		// (c) Source literals at exact 2,048 bytes remain accepted.
		{"lit_exact_2048_input", "fari 2\ninput s \"" + strings.Repeat("a", limits.V1.LiteralBytes) + "\"\n" + okFrame},
		{"lit_exact_2048_set", "fari 2\nset s \"" + strings.Repeat("a", limits.V1.LiteralBytes) + "\"\n" + okFrame},
		{"lit_exact_2048_phrases", "fari 2\nphrases p \"" + strings.Repeat("a", limits.V1.LiteralBytes) + "\"\n" + okFrame},
		{"lit_exact_2048_bind", "fari 2\nx = \"" + strings.Repeat("a", limits.V1.LiteralBytes) + "\"\n" + okFrame},

		// (d) lower and trim.
		{"lower_trim_forms", "fari 2\ninput s \"  HeLLo  \"\nset w \"hello\"\na1 = lower s\na2 = lower(s)\nb1 = trim s\nb2 = trim(s)\nc1 = lower trim s\nc2 = trim lower s\nc3 = trim (first of s)\nexpect c1 in w and c2 == \"hello\" and not empty c3 and a1 == a2 and b1 == b2\nr = match lower trim s\n== lower \"HELLO\" -> true\n_ -> false\nend\ngrant r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err != nil {
				t.Fatalf("Compile failed: %v", err)
			}
			if _, err := CompileGoLibrary([]byte(tc.src), GoLibraryOptions{Package: "p"}); err != nil {
				t.Fatalf("CompileGoLibrary failed: %v", err)
			}
		})
	}
}

func TestTier2ErgonomicsCompileErrors(t *testing.T) {
	okFrame := "q = a <say> \"ok\"\nserve /q $q\n"
	cases := []struct {
		name string
		src  string
		want string
	}{
		// fari 1 rejects all new forms.
		{"f1_bool_send", "fari 1\nx = a <say> true\n", "expected name"},
		{"f1_bool_bind", "fari 1\nx = false\n" + okFrame, "expected name"},
		{"f1_lower", "fari 1\nx = lower \"A\"\n" + okFrame, "expected name"},
		{"f1_trim", "fari 1\nx = trim \" a \"\n" + okFrame, "expected name"},
		{"f1_decision", "fari 1\ndecision foo\nx = a <say> \"ok\"\nend\n", "expected name"},

		// Reserved keywords.
		{"input_bad_word_default", "fari 2\ninput f maybe\n" + okFrame, "bool"},
		{"decision_reserved_name", "fari 2\ndecision true\n" + okFrame + "end\n", "reserved"},
		{"decision_reserved_lower", "fari 2\ndecision lower\n" + okFrame + "end\n", "reserved"},
		{"decision_reserved_trim", "fari 2\ndecision trim\n" + okFrame + "end\n", "reserved"},
		{"decision_reserved_false", "fari 2\ndecision false\n" + okFrame + "end\n", "reserved"},

		// Bool kind mismatches & forbidden positions.
		{"bool_eq_plain", "fari 2\nexpect true == 1\n" + okFrame, "cannot compare"},
		{"bool_eq_text", "fari 2\nexpect true == \"true\"\n" + okFrame, "cannot compare"},
		{"bool_ne_pct", "fari 2\nexpect false != 0%\n" + okFrame, "cannot compare"},
		{"bool_lt", "fari 2\nexpect false < true\n" + okFrame, "cannot compare bool"},
		{"bool_le", "fari 2\nexpect false <= true\n" + okFrame, "cannot compare bool"},
		{"bool_gt", "fari 2\nexpect true > false\n" + okFrame, "cannot compare bool"},
		{"bool_ge", "fari 2\nexpect true >= false\n" + okFrame, "cannot compare bool"},
		{"bool_plus", "fari 2\nx = true plus 1\n" + okFrame, "cannot use bool"},
		{"bool_minus", "fari 2\nx = 1 minus false\n" + okFrame, "cannot use bool"},
		{"bool_times", "fari 2\nx = true times 2\n" + okFrame, "cannot use bool"},
		{"bool_div", "fari 2\nx = true divided by 1\n" + okFrame, "cannot use bool"},
		{"bool_pct_of", "fari 2\nx = true percent of 100\n" + okFrame, "cannot use bool"},
		{"bool_min", "fari 2\nx = min(true, false)\n" + okFrame, "cannot use bool"},
		{"bool_max", "fari 2\nx = max(true, false)\n" + okFrame, "cannot use bool"},
		{"bool_between", "fari 2\nexpect true between 0 and 1\n" + okFrame, "cannot use bool"},
		{"bool_best_score", "fari 2\nx = best of \"a\" : true by highest\n" + okFrame, "cannot use bool"},
		{"bool_best_cand_mix", "fari 2\nx = best of true : 1, \"a\" : 2 by highest\n" + okFrame, "cannot combine"},
		{"bool_prefer_mix", "fari 2\nx = prefer true over \"no\"\n" + okFrame, "cannot combine"},
		{"bool_recourse_mix", "fari 2\nx = true recourse \"no\"\n" + okFrame, "cannot combine"},
		{"bool_match_row_mix", "fari 2\ninput x 1\nr = match x\n1 -> true\n_ -> \"no\"\nend\n" + okFrame, "incompatible kinds"},
		{"bool_match_cell_mix", "fari 2\nr = match true\n\"true\" -> 1\n_ -> 2\nend\n" + okFrame, "cannot compare"},
		{"bool_in_set", "fari 2\nset s \"a\"\nexpect true in s\n" + okFrame, "cannot inspect bool"},
		{"bool_any_in", "fari 2\nset s \"a\"\nexpect any true in s\n" + okFrame, "cannot inspect bool"},
		{"bool_all_in", "fari 2\nset s \"a\"\nexpect all true in s\n" + okFrame, "cannot inspect bool"},
		{"bool_none_in", "fari 2\nset s \"a\"\nexpect none true in s\n" + okFrame, "cannot inspect bool"},
		{"bool_starts", "fari 2\nset s \"a\"\nexpect true starts s\n" + okFrame, "cannot inspect bool"},
		{"bool_ends", "fari 2\nset s \"a\"\nexpect true ends s\n" + okFrame, "cannot inspect bool"},
		{"bool_contains", "fari 2\nset s \"a\"\nexpect true contains s\n" + okFrame, "cannot inspect bool"},
		{"bool_first_of", "fari 2\nx = first of true\n" + okFrame, "cannot inspect bool"},
		{"bool_after", "fari 2\nx = after false\n" + okFrame, "cannot inspect bool"},
		{"bool_count_of", "fari 2\nx = count of true\n" + okFrame, "cannot inspect bool"},
		{"bool_lower", "fari 2\nx = lower true\n" + okFrame, "cannot inspect bool"},
		{"bool_trim", "fari 2\nx = trim false\n" + okFrame, "cannot inspect bool"},
		{"bool_fail", "fari 2\nfail true\n" + okFrame, "fail requires text, not bool"},
		{"bool_match_fail", "fari 2\ninput x 1\nr = match x\n_ -> fail true\nend\n" + okFrame, "fail requires text, not bool"},
		{"bool_expect_because", "fari 2\nexpect 1 == 1 because true\n" + okFrame, "because requires text, not bool"},
		{"bool_ruling_because", "fari 2\ngrant \"ok\" because false\n", "because requires text, not bool"},
		{"bool_recourse_ladder", "fari 2\nrecourse true\n", "cannot contain bool"},
		{"bool_bare_if", "fari 2\ninput f false\nif f\nrest\nend\n" + okFrame, "comparison"},
		{"bool_cancel_lit", "fari 2\np = a <part><01>\nc = a <cancel> true @p\n", "cancel"},
		{"bool_frame_trailing", "fari 2\nx = a <say> true \"extra\"\n", "expected name"},
		{"bool_route_mix_str", "fari 2\ninput c 0\nif c == 0\nx = a <say> true\nserve /ok $x\nelse\ny = a <say> \"yes\"\nserve /ok $y\nend\n", "mixes boolean and non-boolean"},
		{"bool_route_mix_untagged", "fari 2\ninput c 0\ninput u <01>\nif c == 0\nx = a <say> true\nserve /ok $x\nelse\ny = a <say> $u\nserve /ok $y\nend\n", "mixes boolean and non-boolean"},
		{"bool_ruling_mix", "fari 2\ninput c 0\nif c == 0\ngrant true\nelse\ndeny \"no\"\nend\n", "mixes boolean and non-boolean"},
		{"bool_ruling_mix_in_dec", "fari 2\ndecision d\ninput c 0\nif c == 0\ngrant true\nelse\ndeny 1\nend\nend\n", "mixes boolean and non-boolean"},
		{"bool_route_mix_in_dec", "fari 2\ndecision d\ninput c 0\nif c == 0\nx = a <say> true\nserve /ok $x\nelse\ny = a <say> \"no\"\nserve /ok $y\nend\nend\n", "mixes boolean and non-boolean"},

		// Named decision errors.
		{"dec_missing_name", "fari 2\ndecision\n" + okFrame + "end\n", "expected decision NAME"},
		{"dec_extra_tok", "fari 2\ndecision a b\n" + okFrame + "end\n", "expected decision NAME"},
		{"dec_upper_name", "fari 2\ndecision Foo\n" + okFrame + "end\n", "invalid name"},
		{"dec_dup_name", "fari 2\ndecision a\ngrant true\nend\ndecision a\ngrant false\nend\n", "collides"},
		{"dec_dup_pascal", "fari 2\ndecision a_b\ngrant true\nend\ndecision a__b\ngrant false\nend\n", "collides"},
		{"dec_collide_result_sym", "fari 2\ndecision foo\ngrant true\nend\ndecision foo_result\ngrant false\nend\n", "Go identifier"},
		{"dec_collide_input_sym", "fari 2\ndecision foo\ninput x 1\ngrant true\nend\ndecision foo_input\ngrant false\nend\n", "Go identifier"},
		{"dec_collide_default_sym", "fari 2\ndecision foo\ninput x 1\ngrant true\nend\ndecision default_foo_input\ngrant false\nend\n", "Go identifier"},
		{"dec_collide_top_input", "fari 2\ninput foo 1\ndecision foo\ngrant true\nend\n", "duplicate"},
		{"dec_collide_top_set", "fari 2\nset foo \"a\"\ndecision foo\ngrant true\nend\n", "duplicate"},
		{"dec_nested", "fari 2\ndecision a\ndecision b\ngrant true\nend\nend\n", "nested decision"},
		{"dec_in_if", "fari 2\nif 1 == 1\ndecision a\ngrant true\nend\nend\n" + okFrame, "top level"},
		{"dec_in_repeat", "fari 2\nrepeat 1\ndecision a\ngrant true\nend\nend\n" + okFrame, "top level"},
		{"dec_in_match", "fari 2\ninput x 1\nmatch x\n_ -> decision a\nend\n" + okFrame, "simple statement"},
		{"dec_in_recourse", "fari 2\ngrant \"a\"\nrecourse\ndecision b\ngrant true\nend\nend\n", "top level"},
		{"dec_mix_before", "fari 2\nx = 1\ndecision a\ngrant true\nend\n", "cannot mix decision"},
		{"dec_mix_after", "fari 2\ndecision a\ngrant true\nend\nx = 1\n", "cannot mix decision"},
		{"dec_mix_after_repeat", "fari 2\ndecision a\ngrant true\nend\nrepeat 1\nrest\nend\n", "cannot mix decision"},
		{"dec_mix_after_recourse", "fari 2\ndecision a\ngrant true\nend\nrecourse\ngrant false\nend\n", "cannot mix decision"},
		{"dec_with_memory", "fari 2\nmemory m\ncodec gorilla\nretain 4\npersist\nend\ndecision a\ngrant true\nend\n", "memory declarations are not allowed"},
		{"dec_inner_memory", "fari 2\ndecision a\nmemory m\ncodec gorilla\nretain 4\npersist\nend\ngrant true\nend\n", "memory declarations are not allowed"},
		{"dec_empty", "fari 2\ndecision a\nend\n", "empty decision"},
		{"dec_only_input", "fari 2\ndecision a\ninput x 1\nend\n", "empty decision"},
		{"dec_no_send_or_ruling", "fari 2\ndecision a\nx = 1\nend\n", "at least one frame or ruling"},
		{"dec_missing_end", "fari 2\ndecision a\ngrant true\n", "missing end"},
		{"dec_stray_else", "fari 2\ndecision a\ngrant true\nelse\nend\n", "unexpected \"else\""},
		{"dec_unclosed_stream", "fari 2\ndecision a\np = a <part><01>\nend\n", "finish streams"},
		{"dec_shadow_input", "fari 2\ninput x 1\ndecision a\ninput x 2\ngrant true\nend\n", "duplicate"},
		{"dec_shadow_set", "fari 2\nset s \"a\"\ndecision a\nset s \"b\"\ngrant true\nend\n", "duplicate"},
		{"dec_field_collide_shared", "fari 2\ninput a_b 1\ndecision a\ninput a__b 2\ngrant true\nend\n", "collides"},
		{"dec_input_after_body", "fari 2\ndecision a\nx = 1\ninput y 2\ngrant true\nend\n", "start of the decision"},
		{"dec_input_after_set", "fari 2\ndecision a\nset s \"a\"\ninput y 2\ngrant true\nend\n", "start of the decision"},
		{"dec_set_after_body", "fari 2\ndecision a\nx = 1\nset s \"a\"\ngrant true\nend\n", "before body"},
		{"dec_dup_recourse", "fari 2\ndecision a\ngrant \"x\"\nrecourse\ngrant \"y\"\nrecourse\ngrant \"z\"\nend\n", "duplicate recourse"},
		{"dec_with_spawn_after", "fari 2\ndecision a\ngrant true\nend\nspawn ada\n", "cannot mix decision"},
		{"dec_with_spawn_before", "fari 2\nspawn ada\ndecision a\ngrant true\nend\n", "line 3"},

		// Source literal 2,048-byte cap kept.
		{"lit_over_2048_phrases", "fari 2\nphrases p \"" + strings.Repeat("a", limits.V1.LiteralBytes+1) + "\"\n" + okFrame, "2048"},
		{"lit_over_2048_bind", "fari 2\nx = \"" + strings.Repeat("a", limits.V1.LiteralBytes+1) + "\"\n" + okFrame, "2048"},

		// lower and trim errors.
		{"lower_missing_arg", "fari 2\nx = lower\n" + okFrame, "expected value"},
		{"trim_missing_arg", "fari 2\nx = trim\n" + okFrame, "expected value"},
		{"lower_plain", "fari 2\nx = lower 1\n" + okFrame, "cannot inspect plain number"},
		{"trim_plain", "fari 2\nx = trim 1\n" + okFrame, "cannot inspect plain number"},
		{"lower_pct", "fari 2\nx = lower 1%\n" + okFrame, "cannot inspect percent"},
		{"trim_dur", "fari 2\nx = trim 1s\n" + okFrame, "cannot inspect duration"},
		{"lower_count", "fari 2\nx = lower 1k\n" + okFrame, "cannot inspect count"},
		{"trim_size", "fari 2\nx = trim 1KiB\n" + okFrame, "cannot inspect size"},
		{"lower_provisional", "fari 2\np = a <part><01>\nx = lower p\ne = a <end><02> @p\n", "provisional"},
		{"trim_cancelled", "fari 2\np = a <part><01>\nc = a <cancel> @p\nx = trim c\n" + okFrame, "cancelled"},

		// Empty-string served result still rejected at compile time.
		{"empty_say_literal", "fari 2\nx = a <say> \"\"\nserve /out $x\n", "empty utterance"},
		{"empty_say_in_dec", "fari 2\ndecision d\nx = a <say> \"\"\nserve /out $x\nend\n", "empty utterance"},
		{"empty_trim_literal_say", "fari 2\nx = trim \"\"\ny = a <say> $x\n", "empty utterance"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("wanted error containing %q, got %v", tc.want, err)
			}
		})
	}
	// -route rejected on decision files.
	if _, err := CompileGoLibrary([]byte("fari 2\ndecision d\nx = a <say> true\nserve /ok $x\nend\n"), GoLibraryOptions{Package: "p", Route: "/ok"}); err == nil || !strings.Contains(err.Error(), "-route") {
		t.Errorf("expected -route error on decision file, got %v", err)
	}
}

func TestTier2ErgonomicsRuntimeAndExample(t *testing.T) {
	decisionsExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "fari2", "decisions.fari"))
	if err != nil {
		t.Fatalf("read examples/fari2/decisions.fari: %v", err)
	}

	sources := map[string][]byte{}
	add := func(file, fn, route, src string) {
		t.Helper()
		out, err := CompileGoLibrary([]byte(src), GoLibraryOptions{Package: "policy", Function: fn, Route: route})
		if err != nil {
			t.Fatalf("CompileGoLibrary(%s): %v", file, err)
		}
		again, err := CompileGoLibrary([]byte(src), GoLibraryOptions{Package: "policy", Function: fn, Route: route})
		if err != nil || !bytes.Equal(out, again) {
			t.Fatalf("non-deterministic output for %s: %v", file, err)
		}
		assertStdlibOnly(t, file, out)
		sources[file] = out
	}

	// Default (-func omitted / "Run") AND prefixed (-func Pin) AND a second multi-decision file
	// in the exact same package verify zero helper collisions.
	add("decisions.go", "", "", string(decisionsExample))
	add("decisions_prefixed.go", "Pin", "", string(decisionsExample))
	add("decisions_other.go", "", "", `fari 2
input tenant "default"
set global_ok "alpha beta"

decision alpha_check
    input x 1
    set local_words "red"
    if x >= 2 and lower trim tenant in global_ok and "red" in local_words
        grant true
    else
        deny false because "nope"
    end
end

decision beta_check
    input x "  BLUE  "
    set local_words "blue"
    hit = match lower trim x
        in local_words -> true
        _              -> false
    end
    f = a <say> $hit
    serve /hit $f
recourse as err
    f2 = a <say> false
    serve /hit $f2
end

decision gamma_div
    input d 0
    q = 10 divided by d
    expect q == 5
    grant "five"
recourse as err
    deny "caught" because err
end
`)

	// Bool route (-route /emit returning (bool, error)) and non-direct -route with unless/duplicate.
	add("split_route.go", "SplitRoute", "/emit", `fari 2
input n 0
emit = match n
    >= 2 -> true
    _    -> false
end
c = a <say> $emit
serve /emit $c
`)
	add("bool_edges.go", "BoolEdges", "", `fari 2
input def_true true
input skip false
input dup false
input raw <00>
input use_raw false
f = a <say> $def_true
serve /ok $f unless skip == true
if dup == true
    f2 = a <say> false
    serve /ok $f2
end
if use_raw == true
    u = prefer raw over false
    f3 = a <say> $u
    serve /dyn $f3
end
fm = a <say> $def_true
serve /nested/flag $fm
`)
	add("bool_edges_route.go", "BoolEdgesRoute", "/ok", `fari 2
input val false
input skip false
f = a <say> $val
serve /ok $f unless skip == true
`)
	add("bool_ruling_edges.go", "BoolRulingEdges", "", `fari 2
input mode "t"
input raw <01>
match mode
    "t"    -> grant true because "yes"
    "f"    -> deny false because "no"
    "bare" -> defer because "later"
    "raw"  -> grant (prefer raw over false)
    _      -> deny false
end
`)
	add("quoted_bool_str.go", "QuotedBoolStr", "", `fari 2
f = a <say> "true"
serve /ok $f
grant "false"
`)
	add("bool_recourse.go", "BoolRecourse", "", `fari 2
input raw <02>
u = prefer raw over false
f = a <say> $u
serve /ok $f
recourse as err
    deny "recovered" because err
end
`)

	// 65,536-byte text input, lower/trim, and empty-string rejections.
	add("text_ops.go", "TextOps", "", `fari 2
input s ""
input raw <04><01>
input mode "lower"
set needles "needle"
if mode == "lower"
    l = lower s
    a1 = a <say> $l
    serve /out $a1
end
if mode == "trim"
    t = trim s
    a2 = a <say> $t
    serve /out $a2
end
if mode == "trim_empty_echo"
    t = trim s
    seed = a <say> "x"
    e = b <echo> $t @seed
    serve /out $e
end
if mode == "trim_empty_ladder"
    recourse (trim s)
end
if mode == "contains_end"
    found = match lower s
        contains needles -> true
        _                -> false
    end
    a3 = a <say> $found
    serve /found $a3
end
if mode == "lower_raw"
    l = lower raw
    a4 = a <say> $l
    serve /out $a4
end
if mode == "trim_raw"
    t = trim raw
    a5 = a <say> $t
    serve /out $a5
end
if mode == "raw_recourse"
    l = lower raw recourse "fallback"
    a6 = a <say> $l
    serve /out $a6
end
if mode == "ruling_val"
    grant s
end
`)
	add("dec_no_input.go", "", "", `fari 2
decision static_ok
    grant true
end
decision unnamed_check
    x = a <say> "ok"
    serve /out $x
end
`)

	testSrc := `package policy_test

import (
	"slices"
	"strings"
	"testing"

	"example.org/t2nums/policy"
)

func TestErgonomicsRuntime(t *testing.T) {
	// 1. Committed examples/fari2/decisions.fari: 3 generated functions, no mode input, bool fields.
	vRes, err := policy.ValidatePin(policy.ValidatePinInput{StrictFlag: false, AllowSpill: true})
	var _ bool = vRes.Valid
	if err != nil || !vRes.Valid || vRes.Routes["/valid"] != "true" {
		t.Fatalf("ValidatePin ok: %+v %v", vRes, err)
	}
	if _, err := policy.ValidatePin(policy.ValidatePinInput{StrictFlag: true, AllowSpill: true}); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("ValidatePin conflict: %v", err)
	}
	nRes, err := policy.NormalizeRequest(policy.NormalizeRequestInput{RawModel: "  AuTo:Complex  "})
	var _ bool = nRes.WasEmpty
	var _ bool = nRes.IsAuto
	if err != nil || nRes.WasEmpty || !nRes.IsAuto || nRes.Routes["/was_empty"] != "false" || nRes.Routes["/is_auto"] != "true" {
		t.Fatalf("NormalizeRequest auto prefix: %+v %v", nRes, err)
	}
	nEmpty, err := policy.NormalizeRequest(policy.NormalizeRequestInput{RawModel: "     "})
	if err != nil || !nEmpty.WasEmpty || nEmpty.IsAuto {
		t.Fatalf("NormalizeRequest spaces: %+v %v", nEmpty, err)
	}
	pRes, err := policy.PersistedSpillover(policy.PersistedSpilloverInput{SoftWorkerPin: true, CodexCatalog: false})
	var _ bool = pRes.Persisted
	if err != nil || !pRes.Persisted || !slices.Equal(pRes.Last, []uint16{1}) {
		t.Fatalf("PersistedSpillover true: %+v %v", pRes, err)
	}
	pFalse, err := policy.PersistedSpillover(policy.PersistedSpilloverInput{SoftWorkerPin: true, CodexCatalog: true})
	if err != nil || pFalse.Persisted || pFalse.Routes["/persisted"] != "false" || !slices.Equal(pFalse.Last, []uint16{0}) {
		t.Fatalf("PersistedSpillover false: %+v %v", pFalse, err)
	}

	// Prefixed (-func Pin) generated functions coexist cleanly.
	if pv, err := policy.PinValidatePin(policy.PinValidatePinInput{}); err != nil || !pv.Valid {
		t.Fatalf("PinValidatePin: %+v %v", pv, err)
	}

	// Shared input + colliding sibling local input/set names + decision recourse tail.
	if ar, err := policy.AlphaCheck(policy.AlphaCheckInput{Tenant: " ALPHA ", X: 2}); err != nil || !ar.Value || ar.Ruling != "grant" {
		t.Fatalf("AlphaCheck: %+v %v", ar, err)
	}
	if ar, err := policy.AlphaCheck(policy.DefaultAlphaCheckInput()); err != nil || ar.Value || ar.Ruling != "deny" || ar.Reason != "nope" {
		t.Fatalf("AlphaCheck default: %+v %v", ar, err)
	}
	if br, err := policy.BetaCheck(policy.DefaultBetaCheckInput()); err != nil || !br.Hit {
		t.Fatalf("BetaCheck default: %+v %v", br, err)
	}
	if br, err := policy.BetaCheck(policy.BetaCheckInput{X: "red"}); err != nil || br.Hit {
		t.Fatalf("BetaCheck red (must not see alpha_check local set): %+v %v", br, err)
	}
	if gr, err := policy.GammaDiv(policy.GammaDivInput{D: 0}); err != nil || gr.Ruling != "deny" || gr.Value != "caught" || !strings.Contains(gr.Reason, "division by zero") {
		t.Fatalf("GammaDiv 0: %+v %v", gr, err)
	}
	if gr, err := policy.GammaDiv(policy.GammaDivInput{D: 2}); err != nil || gr.Ruling != "grant" || gr.Value != "five" {
		t.Fatalf("GammaDiv 2: %+v %v", gr, err)
	}

	// Decision with no named inputs takes []uint16 (nil only when undeclared).
	if sr, err := policy.StaticOk(nil); err != nil || !sr.Value {
		t.Fatalf("StaticOk: %+v %v", sr, err)
	}
	if _, err := policy.UnnamedCheck([]uint16{1}); err == nil {
		t.Fatal("UnnamedCheck accepted non-nil undeclared input")
	}

	// 2. Bool routes, defaults, unserved vs false, duplicate false, -route (bool, error), bad untagged.
	var _ func(policy.SplitRouteInput) (bool, error) = policy.SplitRoute
	if got, err := policy.SplitRoute(policy.SplitRouteInput{N: 2}); err != nil || !got {
		t.Fatalf("SplitRoute 2: %v %v", got, err)
	}
	if got, err := policy.SplitRoute(policy.SplitRouteInput{N: 1}); err != nil || got {
		t.Fatalf("SplitRoute 1: %v %v", got, err)
	}
	beDef := policy.DefaultBoolEdgesInput()
	if !beDef.DefTrue {
		t.Fatalf("DefaultBoolEdgesInput.DefTrue = false")
	}
	// Served false populates Routes["/ok"] = "false".
	beFalse, err := policy.BoolEdges(policy.BoolEdgesInput{DefTrue: false, Raw: []uint16{0}})
	if err != nil || beFalse.Ok || beFalse.Routes["/ok"] != "false" || beFalse.Routes["/nested/flag"] != "false" {
		t.Fatalf("BoolEdges false: %+v %v", beFalse, err)
	}
	// Skipped route leaves Routes["/ok"] absent.
	beSkip, err := policy.BoolEdges(policy.BoolEdgesInput{DefTrue: false, Skip: true, Raw: []uint16{0}})
	if err != nil || beSkip.Ok {
		t.Fatalf("BoolEdges skip: %+v %v", beSkip, err)
	}
	if _, exists := beSkip.Routes["/ok"]; exists {
		t.Fatalf("BoolEdges skip set /ok: %+v", beSkip.Routes)
	}
	// Duplicate serve after false still rejected.
	if _, err := policy.BoolEdges(policy.BoolEdgesInput{DefTrue: false, Dup: true, Raw: []uint16{0}}); err == nil || !strings.Contains(err.Error(), "duplicate route") {
		t.Fatalf("BoolEdges dup after false: %v", err)
	}
	// Non-direct -route /ok: false -> false, nil; skipped -> missing route error.
	if got, err := policy.BoolEdgesRoute(policy.BoolEdgesRouteInput{Val: false}); err != nil || got {
		t.Fatalf("BoolEdgesRoute false: %v %v", got, err)
	}
	if _, err := policy.BoolEdgesRoute(policy.BoolEdgesRouteInput{Val: true, Skip: true}); err == nil || !strings.Contains(err.Error(), "missing route /ok") {
		t.Fatalf("BoolEdgesRoute skip: %v", err)
	}
	// Non-<00>/<01> untagged word rejected by decodeBool (both serve and ruling, and catchable by recourse).
	for _, bad := range [][]uint16{{2}, {0, 1}, {1, 0}, {15}} {
		if _, err := policy.BoolEdges(policy.BoolEdgesInput{UseRaw: true, Raw: bad}); err == nil || !strings.Contains(err.Error(), "expected boolean") {
			t.Fatalf("BoolEdges raw %v: %v", bad, err)
		}
		if _, err := policy.BoolRulingEdges(policy.BoolRulingEdgesInput{Mode: "raw", Raw: bad}); err == nil || !strings.Contains(err.Error(), "expected boolean") {
			t.Fatalf("BoolRulingEdges raw %v: %v", bad, err)
		}
	}
	if rr, err := policy.BoolRecourse(policy.BoolRecourseInput{Raw: []uint16{2}}); err != nil || rr.Value != "recovered" || !strings.Contains(rr.Reason, "expected boolean") {
		t.Fatalf("BoolRecourse: %+v %v", rr, err)
	}
	// Bool ruling Value field has Go type bool; bare defer leaves false.
	brBare, err := policy.BoolRulingEdges(policy.BoolRulingEdgesInput{Mode: "bare"})
	var _ bool = brBare.Value
	if err != nil || brBare.Ruling != "defer" || brBare.Value || brBare.Reason != "later" {
		t.Fatalf("BoolRulingEdges bare: %+v %v", brBare, err)
	}
	if brT, err := policy.BoolRulingEdges(policy.BoolRulingEdgesInput{Mode: "t"}); err != nil || !brT.Value {
		t.Fatalf("BoolRulingEdges t: %+v %v", brT, err)
	}
	// Quoted "true"/"false" remain string, not bool.
	qb, err := policy.QuotedBoolStr(nil)
	var _ string = qb.Ok
	var _ string = qb.Value
	if err != nil || qb.Ok != "true" || qb.Value != "false" {
		t.Fatalf("QuotedBoolStr: %+v %v", qb, err)
	}

	// 3. Text input 65,536 accepted, 65,537 rejected; ruling value 32,768 accepted, 32,769 rejected.
	big := "  " + strings.Repeat("A", 65536-10) + "NEEDLE  "
	if len(big) != 65536 {
		t.Fatalf("unexpected big len %d", len(big))
	}
	if res, err := policy.TextOps(policy.TextOpsInput{Mode: "contains_end", S: big}); err != nil || !res.Found {
		t.Fatalf("65536 contains_end: %+v %v", res, err)
	}
	if res, err := policy.TextOps(policy.TextOpsInput{Mode: "trim", S: big}); err != nil || len(res.Out) != 65532 {
		t.Fatalf("65536 trim: len=%d err=%v", len(res.Out), err)
	}
	if res, err := policy.TextOps(policy.TextOpsInput{Mode: "lower", S: strings.Repeat("Z", 65536)}); err != nil || res.Out != strings.Repeat("z", 65536) {
		t.Fatalf("65536 lower: len=%d err=%v", len(res.Out), err)
	}
	if _, err := policy.TextOps(policy.TextOpsInput{Mode: "contains_end", S: strings.Repeat("a", 65537)}); err == nil || !strings.Contains(err.Error(), "65536") {
		t.Fatalf("65537 accepted or wrong err: %v", err)
	}
	if res, err := policy.TextOps(policy.TextOpsInput{Mode: "ruling_val", S: strings.Repeat("a", 32768)}); err != nil || len(res.Value) != 32768 {
		t.Fatalf("ruling 32768: len=%d err=%v", len(res.Value), err)
	}
	if _, err := policy.TextOps(policy.TextOpsInput{Mode: "ruling_val", S: strings.Repeat("a", 32769)}); err == nil || !strings.Contains(err.Error(), "65536 symbols") {
		t.Fatalf("ruling 32769: %v", err)
	}

	// 4. Exhaustive ASCII lower (0x20..0x7E) & trim vs Go stdlib.
	var allASCII strings.Builder
	for b := byte(0x20); b <= 0x7e; b++ {
		allASCII.WriteByte(b)
	}
	resLower, err := policy.TextOps(policy.TextOpsInput{Mode: "lower", S: allASCII.String()})
	if err != nil || resLower.Out != strings.ToLower(allASCII.String()) {
		t.Fatalf("lower ASCII mismatch: err=%v", err)
	}
	for _, in := range []string{"a", " a", "a ", "   a   b   ", "   !~   "} {
		rt, err := policy.TextOps(policy.TextOpsInput{Mode: "trim", S: in})
		if err != nil || rt.Out != strings.TrimSpace(in) {
			t.Fatalf("trim(%q) = %q (%v), want %q", in, rt.Out, err, strings.TrimSpace(in))
		}
	}
	// Non-printable ASCII and non-ASCII rejected on string input.
	for _, bad := range []string{"\t", "\n", "\r", "\v", "\f", "\x00", "\x7f", "é", "É", "\u212a", "\u00a0", "☃"} {
		if _, err := policy.TextOps(policy.TextOpsInput{Mode: "contains_end", S: bad}); err == nil {
			t.Fatalf("TextOps accepted non-printable/non-ASCII %q", bad)
		}
	}
	// Non-printable/non-ASCII raw glyph bytes & odd nibble rejected by lower/trim (and catchable).
	for _, bad := range [][]uint16{{4}, {0, 9}, {0, 10}, {7, 15}, {12, 3, 10, 9}, {14, 2, 8, 4, 10, 10}, {12, 2, 10, 0}} {
		if _, err := policy.TextOps(policy.TextOpsInput{Mode: "lower_raw", Raw: bad}); err == nil {
			t.Fatalf("lower_raw accepted %v", bad)
		}
		if _, err := policy.TextOps(policy.TextOpsInput{Mode: "trim_raw", Raw: bad}); err == nil {
			t.Fatalf("trim_raw accepted %v", bad)
		}
		if rr, err := policy.TextOps(policy.TextOpsInput{Mode: "raw_recourse", Raw: bad}); err != nil || rr.Out != "fallback" {
			t.Fatalf("raw_recourse %v: %+v %v", bad, rr, err)
		}
	}

	// 5. Empty-string results remain rejected at runtime (say, echo->serve, recourse ladder).
	for _, mode := range []string{"trim", "trim_empty_echo", "trim_empty_ladder"} {
		if _, err := policy.TextOps(policy.TextOpsInput{Mode: mode, S: "   "}); err == nil {
			t.Fatalf("mode %s accepted empty trimmed result", mode)
		}
	}
	if _, err := policy.TextOps(policy.TextOpsInput{Mode: "lower", S: ""}); err == nil {
		t.Fatal("lower empty say accepted")
	}
}
`
	runTempGoTest(t, sources, testSrc)
}

func TestTier2ErgonomicsExecutableDecisionsAndLongInput(t *testing.T) {
	wireDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	build := func(name, src string) string {
		t.Helper()
		goSrc, err := Compile([]byte(src))
		if err != nil {
			t.Fatalf("Compile %s: %v", name, err)
		}
		mainFile := filepath.Join(dir, name+".go")
		exe := filepath.Join(dir, name)
		if err := os.WriteFile(mainFile, goSrc, 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "build", "-mod=readonly", "-o", exe, mainFile)
		cmd.Dir = wireDir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, out)
		}
		return exe
	}
	run := func(exe string, args ...string) (string, error) {
		cmd := exec.Command(exe, args...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	decExe := build("multi", `fari 2
decision one
    input flag false
    grant flag
end
decision two
    input s ""
    set k "needle"
    if lower s contains k
        grant true
    else
        grant false
    end
end
`)
	if out, err := run(decExe); err == nil || !strings.Contains(out, "-decision") || !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Fatalf("expected -decision prompt, got err=%v out=%q", err, out)
	}
	if out, err := run(decExe, "-decision", "nope"); err == nil || !strings.Contains(out, "unknown decision") {
		t.Fatalf("expected unknown decision, got err=%v out=%q", err, out)
	}
	if out, err := run(decExe, "-decision", "one", "-set", "flag=yes"); err == nil || !strings.Contains(out, "expected true or false") {
		t.Fatalf("expected bool parse error, got err=%v out=%q", err, out)
	}
	if out, err := run(decExe, "-decision", "one", "-set", "flag=true"); err != nil || !strings.Contains(out, `ruling: grant value="true"`) {
		t.Fatalf("multi_one: err=%v out=%q", err, out)
	}
	big := strings.Repeat("a", 65536-6) + "NEEDLE"
	if out, err := run(decExe, "-decision=two", "-set", "s="+big); err != nil || !strings.Contains(out, `ruling: grant value="true"`) {
		t.Fatalf("multi_big: err=%v out=%q", err, out)
	}
	if out, err := run(decExe, "-decision=two", "-set", "s="+strings.Repeat("a", 65537)); err == nil || !strings.Contains(out, "65536") {
		t.Fatalf("multi_toobig: err=%v out=%q", err, out)
	}

	// Single-decision file runs without -decision, and committed decisions.fari compiles cleanly.
	singleExe := build("single", "fari 2\ndecision solo\ngrant true\nend\n")
	if out, err := run(singleExe); err != nil || !strings.Contains(out, `ruling: grant value="true"`) {
		t.Fatalf("single: err=%v out=%q", err, out)
	}
	exampleSrc, err := os.ReadFile(filepath.Join("..", "..", "examples", "fari2", "decisions.fari"))
	if err != nil {
		t.Fatal(err)
	}
	exampleExe := build("decisions_example", string(exampleSrc))
	if out, err := run(exampleExe, "-decision", "validate_pin", "-set", "strict_flag=true", "-set", "allow_spill=true"); err == nil || !strings.Contains(out, "mutually exclusive") {
		t.Fatalf("decisions_example conflict: err=%v out=%q", err, out)
	}

	// Bool serve executable also compiles and rejects non-bool untagged word.
	boolServeExe := build("bool_serve", "fari 2\ninput raw <02>\nu = prefer raw over false\nx = a <say> $u\nserve /ok $x\n")
	if out, err := run(boolServeExe); err == nil || !strings.Contains(out, "expected boolean") {
		t.Fatalf("bool_serve bad raw: err=%v out=%q", err, out)
	}

	// Wire frame cap (4,096 symbols = 2,048 bytes) still enforced in executable mode.
	wireExe := build("wire_over", "fari 2\ninput s \"\"\nx = a <say> $s\nserve /out $x\n")
	if out, err := run(wireExe, "-set", "s="+strings.Repeat("a", 2049)); err == nil {
		t.Fatalf("wire_over accepted 2049-byte frame send: %q", out)
	}
}

func TestTier2ErgonomicsPilotFixturesParity(t *testing.T) {
	// Verbatim pilot programs from nectere-fari-decisions (AC5).
	// split_hint has no string inputs, so its generated Go is byte-identical to pre-t2e (a7731cfe / ca430f2d).
	// member_pin_policy and task_tier have string inputs, so their encodeText helper shifts 2048 -> 65536.
	cases := []struct {
		name     string
		pkg      string
		fn       string
		route    string
		src      string
		wantPre  string
		wantPost string
		usesText bool
	}{
		{
			name:     "member_pin_policy",
			pkg:      "swarm",
			fn:       "DecideMemberPinPolicy",
			src:      pilotMemberPinPolicy,
			wantPre:  "2f297d11f2ea6239",
			wantPost: "3825ae33c319c16c",
			usesText: true,
		},
		{
			name:     "task_tier",
			pkg:      "placement",
			fn:       "ClassifyTaskTier",
			src:      pilotTaskTier,
			wantPre:  "48075daa82db8349",
			wantPost: "53126c148a967176",
			usesText: true,
		},
		{
			name:     "split_hint_route",
			pkg:      "routing",
			fn:       "DecideGraphSplitHint",
			route:    "/emit",
			src:      pilotSplitHint,
			wantPre:  "a7731cfecd4e32cd",
			wantPost: "a7731cfecd4e32cd",
			usesText: false,
		},
		{
			name:     "split_hint_full",
			pkg:      "routing",
			fn:       "DecideGraphSplitHintFull",
			src:      pilotSplitHint,
			wantPre:  "ca430f2d5ef033ff",
			wantPost: "ca430f2d5ef033ff",
			usesText: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err != nil {
				t.Fatalf("Compile: %v", err)
			}
			out, err := CompileGoLibrary([]byte(tc.src), GoLibraryOptions{
				Package:  tc.pkg,
				Function: tc.fn,
				Route:    tc.route,
			})
			if err != nil {
				t.Fatalf("CompileGoLibrary: %v", err)
			}
			assertStdlibOnly(t, tc.name+".go", out)
			got := fmt.Sprintf("%x", sha256.Sum256(out))[:16]
			if got != tc.wantPost {
				t.Errorf("sha256 prefix = %s, want %s", got, tc.wantPost)
			}
			if tc.usesText {
				// Replacing only the two 65536 encodeText lines back to 2048 must recover the exact pre-t2e digest.
				reverted := strings.Replace(string(out),
					"if len(s) > 65536 {\n\t\treturn nil, errors.New(\"string input exceeds 65536 ASCII bytes\")\n\t}",
					"if len(s) > 2048 {\n\t\treturn nil, errors.New(\"string input exceeds 2048 ASCII bytes\")\n\t}",
					1)
				revHex := fmt.Sprintf("%x", sha256.Sum256([]byte(reverted)))[:16]
				if revHex != tc.wantPre {
					t.Errorf("reverted sha256 prefix = %s, want pre-t2e %s (unexpected diff beyond encodeText 2048->65536)", revHex, tc.wantPre)
				}
			}
		})
	}
}

const pilotMemberPinPolicy = `# Member model-pin and cascade spillover truth tables (Tier 1 Fari 2 forms).
# Go gathers raw string/role/catalog facts; Fari enforces exclusivity and makes every policy choice.
fari 2

input mode                   "pin"
input raw_empty              <00>
input is_auto_req            <00>
input explicit_flag          <00>
input allow_spill            <00>
input strict_flag            <00>
input worker_like            <00>
input verifier_reserve       <00>
input policy_force_strict    <00>
input policy_allow_spill     <00>
input policy_was_empty       <00>
input policy_explicit_pin    <00>
input policy_soft_worker_pin <00>
input req_explicit_pin       <00>
input is_auto                <00>
input lite_cascade           <00>
input is_anthropic           <00>
input is_flash_trust         <00>
input anthropic_exhausted    <00>
input strict_cross_family    <00>
input codex_catalog          <00>

if mode == "validate"
    v_res = match strict_flag | allow_spill
        <01> | <01> -> fail "strict_model_pin and allow_spillover are mutually exclusive"
        _    | _    -> "ok"
    end
    vf = a <say> $v_res
    serve /valid $vf
else
    if mode == "pin"
        pin_kind = match strict_flag | allow_spill | explicit_flag | raw_empty | is_auto_req
            <01> | <01> | _    | _    | _    -> fail "strict_model_pin and allow_spillover are mutually exclusive"
            <01> | _    | <01> | _    | _    -> "force_strict"
            <01> | _    | _    | <00> | <00> -> "force_strict"
            _    | <00> | <01> | _    | _    -> "implicit_strict"
            _    | _    | <01> | _    | _    -> "explicit_soft"
            _    | _    | _    | <00> | <00> -> "explicit_soft"
            _    | _    | _    | _    | _    -> "none"
        end
        was_empty_s = match raw_empty
            <01> -> "yes"
            _    -> "no"
        end
        is_auto_s = match is_auto_req
            <01> -> "yes"
            _    -> "no"
        end
        explicit_s = match pin_kind
            "none" -> "no"
            _      -> "yes"
        end
        strict_s = match pin_kind
            "force_strict"    -> "yes"
            "implicit_strict" -> "yes"
            _                 -> "no"
        end
        soft_s = match pin_kind | worker_like | verifier_reserve
            "explicit_soft" | <01> | <00> -> "yes"
            _               | _    | _    -> "no"
        end
        force_strict_s = match pin_kind
            "force_strict" -> "yes"
            _              -> "no"
        end
        allow_spill_s = match allow_spill
            <01> -> "yes"
            _    -> "no"
        end
        f_empty = a <say> $was_empty_s
        serve /was_empty $f_empty
        f_auto = a <say> $is_auto_s
        serve /is_auto $f_auto
        f_exp = a <say> $explicit_s
        serve /explicit_pin $f_exp
        f_str = a <say> $strict_s
        serve /strict_pin $f_str
        f_soft = a <say> $soft_s
        serve /soft_pin $f_soft
        f_fstr = a <say> $force_strict_s
        serve /force_strict $f_fstr
        f_asp = a <say> $allow_spill_s
        serve /allow_spill $f_asp
    else
        if mode == "persisted"
            pers = match policy_allow_spill | policy_soft_worker_pin | codex_catalog
                <01> | _    | _    -> "yes"
                _    | <01> | <00> -> "yes"
                _    | _    | _    -> "no"
            end
            f_pers = a <say> $pers
            serve /persisted $f_pers
        else
            if mode == "spawn"
                sp = match policy_force_strict | policy_allow_spill | is_auto | policy_was_empty | req_explicit_pin | lite_cascade | verifier_reserve | policy_explicit_pin | is_anthropic | is_flash_trust | policy_soft_worker_pin | codex_catalog | anthropic_exhausted | strict_cross_family
                    <01> | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    -> "no"
                    _    | <01> | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    -> "yes"
                    _    | _    | <01> | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    -> "yes"
                    _    | _    | _    | <01> | <00> | _    | _    | _    | _    | _    | _    | _    | _    | _    -> "yes"
                    _    | _    | _    | _    | <00> | <01> | _    | _    | _    | _    | _    | _    | _    | _    -> "yes"
                    _    | _    | _    | _    | _    | _    | <01> | <00> | _    | _    | _    | _    | _    | _    -> "yes"
                    _    | _    | _    | _    | _    | _    | <01> | _    | <01> | _    | _    | _    | _    | _    -> "yes"
                    _    | _    | _    | _    | _    | _    | _    | _    | _    | <01> | _    | _    | _    | _    -> "yes"
                    _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | <01> | <00> | _    | _    -> "yes"
                    _    | _    | _    | _    | <00> | _    | _    | _    | <01> | _    | _    | _    | <01> | <00> -> "yes"
                    _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    | _    -> "no"
                end
                f_sp = a <say> $sp
                serve /spawn_spill $f_sp
            else
                fail "unknown member pin policy mode"
            end
        end
    end
end
`

const pilotTaskTier = `fari 2
# Task tier, multi-file scope, and concurrency signal classification.
# Go trims/lowercases, tokenizes (via TokenizeModelText), counts distinct
# normalized paths, sanitizes non-printable-ASCII bytes to '|', and chunks
# inputs past 2,048 bytes using the monotone-OR prior_* accumulators.
# Every word list, phrase list, prefix, glob marker, threshold, and precedence
# decision lives here.

input name ""
input name_tokens ""
input purpose ""
input purpose_tokens ""
input conc_text ""
input conc_tokens ""
input path_items ""
input path_raw ""
input path_count 0
input read_only 0

input prior_complex 0
input prior_mutating 0
input prior_lite_match 0
input prior_std_match 0
input prior_conc 0
input prior_glob 0

set lite_bases "scout explore inv inventory sum summary extract lint index map triage catalog t0 r0 recon audit read check inspect scan search leaf probe"
set lite_prefixes "scout_ explore_ inv_ inventory_ sum_ summary_ extract_ lint_ index_ map_ triage_ catalog_ t0_ r0_ recon_ audit_ read_ check_ inspect_ scan_ search_ leaf_ probe_ scout- explore- inv- inventory- sum- summary- extract- lint- index- map- triage- catalog- t0- r0- recon- audit- read- check- inspect- scan- search- leaf- probe-"
set standard_bases "test tests unit doc docs readme fmt format gofmt chore clean cleanup config cfg yaml json schema typo rename helper util stub mock fixture validate verify"
set standard_prefixes "test_ tests_ unit_ doc_ docs_ readme_ fmt_ format_ gofmt_ chore_ clean_ cleanup_ config_ cfg_ yaml_ json_ schema_ typo_ rename_ helper_ util_ stub_ mock_ fixture_ validate_ verify_ test- tests- unit- doc- docs- readme- fmt- format- gofmt- chore- clean- cleanup- config- cfg- yaml- json- schema- typo- rename- helper- util- stub- mock- fixture- validate- verify-"

set lite_keywords "scout scouting explore exploratory inventory inv summarize summary extract extraction lint linting index indexing map mapping triage catalog recon reconnaissance audit auditing read check checking inspect inspecting inspection scan scanning search searching grep probe probing leaf boilerplate trivial mechanical lookup list"
set standard_keywords "test tests testing unit doc docs documentation docstring comment comments markdown readme changelog typo typos format formatting gofmt cleanup chore rename renaming config configs yaml json schema fixture fixtures mock mocks stub stubs helper helpers validate validation verify verification standard routine straightforward minor"
set mutating_keywords "implement implements implemented implementing impl fix fixes fixed fixing hotfix patch patches patched patching edit edits edited editing modify modifies modified modifying write writes writing update updates updating upgrade upgrades upgrading integrate integrates integrating integration deploy deploys deployed deploying debug debugging add adds adding create creates creating remove delete build builds building"
set complex_keywords "architect architecture architectural design redesign refactor refactors refactored refactoring migrate migrates migrated migration rewrite rewrites rewriting security vulnerability auth oauth cryptographic crypto consensus accord concurrency concurrent race deadlock mutex distributed protocol compiler scheduler engine core kernel critical complex deep synthesize synthesis"
set conc_keywords "concurrency concurrent concurrently lockfree waitfree race races racing racy mutex mutexes rwmutex rwlock spinlock deadlock deadlocks livelock semaphore semaphores waitgroup atomic atomics atomically ha failover quorum consensus replication replicate replicated federation federated federate comlink comlinkbridge comlinkd"

phrases conc_phrases "lock-free, lock free, wait-free, wait free, race-condition, race condition, data-race, data race, high-availability, high availability, compare-and-swap, split-brain, split brain, comlink"
phrases complex_phrases "root-cause, root cause, threat model"
phrases lite_phrases "read-only, read only, readonly, flash-lite, flash lite, cost_tier=trivial, cost-tier=trivial, status check, health check, file list, symbol index"
phrases standard_phrases "unit test, unit tests, smoke test, clean up, small fix, minor fix, simple fix, config update, doc update, update doc, update docs"

set glob_exact "."
phrases glob_parts "**"

is_complex = match prior_complex | name_tokens | purpose_tokens | purpose
    1 | _ | _ | _ -> "yes"
    _ | any in complex_keywords | _ | _ -> "yes"
    _ | _ | any in complex_keywords | _ -> "yes"
    _ | _ | _ | contains complex_phrases -> "yes"
    _ | _ | _ | _ -> "no"
end

is_mutating = match prior_mutating | name_tokens | purpose_tokens
    1 | _ | _ -> "yes"
    _ | any in mutating_keywords | _ -> "yes"
    _ | _ | any in mutating_keywords -> "yes"
    _ | _ | _ -> "no"
end

has_lite = match prior_lite_match | name | purpose | purpose_tokens
    1 | _ | _ | _ -> "yes"
    _ | in lite_bases | _ | _ -> "yes"
    _ | starts lite_prefixes | _ | _ -> "yes"
    _ | _ | contains lite_phrases | _ -> "yes"
    _ | _ | _ | any in lite_keywords -> "yes"
    _ | _ | _ | _ -> "no"
end

has_std = match prior_std_match | name | is_mutating | purpose_tokens | purpose
    1 | _ | _ | _ | _ -> "yes"
    _ | in standard_bases | _ | _ | _ -> "yes"
    _ | starts standard_prefixes | _ | _ | _ -> "yes"
    _ | _ | "yes" | _ | _ -> "yes"
    _ | _ | _ | any in standard_keywords | _ -> "yes"
    _ | _ | _ | _ | contains standard_phrases -> "yes"
    _ | _ | _ | _ | _ -> "no"
end

has_conc = match prior_conc | conc_text | conc_tokens
    1 | _ | _ -> "yes"
    _ | contains conc_phrases | _ -> "yes"
    _ | _ | any in conc_keywords -> "yes"
    _ | _ | _ -> "no"
end

has_glob = match prior_glob | path_items | path_raw
    1 | _ | _ -> "yes"
    _ | any in glob_exact | _ -> "yes"
    _ | _ | contains glob_parts -> "yes"
    _ | _ | _ -> "no"
end

multi_file = match has_glob | path_count
    "yes" | _ -> "yes"
    _ | >= 3 -> "yes"
    _ | _ -> "no"
end

multi_file_conc = match multi_file | has_conc
    "yes" | "yes" -> "yes"
    _ | _ -> "no"
end

lite_tier = match is_complex | is_mutating | has_lite
    "yes" | _ | _ -> "no"
    _ | "yes" | _ -> "no"
    _ | _ | "yes" -> "yes"
    _ | _ | _ -> "no"
end

# Sentinel "none" encodes Go's "" because ` + "`" + `serve` + "`" + ` requires a nonempty payload
# (grant "" is Tier 2; docs/fari2.md section 11 item 9).
auto_tier = match lite_tier | read_only | is_complex | has_conc | has_std
    "yes" | _ | _ | _ | _ -> "trivial"
    _ | 1 | _ | _ | _ -> "trivial"
    _ | _ | "yes" | _ | _ -> "none"
    _ | _ | _ | "yes" | _ -> "none"
    _ | _ | _ | _ | "yes" -> "standard"
    _ | _ | _ | _ | _ -> "none"
end

f_complex = a <say> $is_complex
serve /complex $f_complex
f_mutating = a <say> $is_mutating
serve /mutating $f_mutating
f_lite_match = a <say> $has_lite
serve /lite_match $f_lite_match
f_std_match = a <say> $has_std
serve /std_match $f_std_match
f_conc = a <say> $has_conc
serve /conc $f_conc
f_glob = a <say> $has_glob
serve /glob $f_glob
f_multi_file = a <say> $multi_file
serve /multi_file $f_multi_file
f_multi_file_conc = a <say> $multi_file_conc
serve /multi_file_conc $f_multi_file_conc
f_lite_tier = a <say> $lite_tier
serve /lite_tier $f_lite_tier
f_auto_tier = a <say> $auto_tier
serve /auto_tier $f_auto_tier
`

const pilotSplitHint = `fari 2
# Advisory graph_split_hint policy for routing.ShouldEmitGraphSplitHint.
# Go clamps negative signed int inputs to 0 (Fari 2 numbers are unsigned uint64;
# every threshold below is strictly positive). Every threshold and choice lives here.
# Thresholds match routing.DefaultGraphSplitMin* (policy.go:56-58):
#   churn_count >= 2 (or churn_count >= 1 and prior_switches >= 1)
#   owned_path_count >= 4
#   recent_errors >= 2

input churn_count 0
input prior_switches 0
input owned_path_count 0
input recent_errors 0

emit = match churn_count | prior_switches | owned_path_count | recent_errors
    >= 2 | _    | >= 4 | >= 2 -> "yes"
    >= 1 | >= 1 | >= 4 | >= 2 -> "yes"
    _    | _    | _    | _    -> "no"
end

choice = a <say> $emit
serve /emit $choice
`
