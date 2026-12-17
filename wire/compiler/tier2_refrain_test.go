package compiler

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTier2RefrainAndEncoreCompileErrors(t *testing.T) {
	ok := "grant \"ok\"\n"
	cases := []struct {
		name string
		src  string
		want string
	}{
		// Header, names, parameters, arity.
		{"dup_refrain", "fari 2\nrefrain f()\nreturn 1\nend\nrefrain f()\nreturn 2\nend\n" + ok, "duplicate or reserved"},
		{"reserved_name_return", "fari 2\nrefrain return()\nreturn 1\nend\n" + ok, "duplicate or reserved"},
		{"reserved_name_min", "fari 2\nrefrain min()\nreturn 1\nend\n" + ok, "duplicate or reserved"},
		{"reserved_name_encore", "fari 2\nrefrain encore()\nreturn 1\nend\n" + ok, "duplicate or reserved"},
		{"collide_input", "fari 2\ninput f 1\nrefrain f()\nreturn 1\nend\n" + ok, "duplicate or reserved"},
		{"collide_set", "fari 2\nset f \"a\"\nrefrain f()\nreturn 1\nend\n" + ok, "duplicate or reserved"},
		{"collide_set_after", "fari 2\nrefrain f()\nreturn 1\nend\nset f \"a\"\n" + ok, "duplicate or reserved"},
		{"collide_memory", "fari 2\nmemory m\ncodec gorilla\nretain 4\npersist\nend\nrefrain m()\nreturn 1\nend\n" + ok, "duplicate or reserved"},
		{"collide_local", "fari 2\nrefrain f()\nreturn 1\nend\nf = 2\n" + ok, "duplicate or reserved"},
		{"collide_decision", "fari 2\nrefrain f()\nreturn 1\nend\ndecision f\ngrant true\nend\n", "duplicate or reserved"},
		{"collide_dec_input", "fari 2\nrefrain f()\nreturn 1\nend\ndecision d\ninput f 1\ngrant true\nend\n", "duplicate or reserved"},
		{"missing_parens", "fari 2\nrefrain f\nreturn 1\nend\n" + ok, "expected refrain"},
		{"dup_param", "fari 2\nrefrain f(x, x)\nreturn x\nend\n" + ok, "duplicate or reserved"},
		{"reserved_param", "fari 2\nrefrain f(depth)\nreturn 1\nend\n" + ok, "duplicate or reserved"},
		{"param_same_as_refrain", "fari 2\nrefrain f(f)\nreturn f\nend\n" + ok, "duplicate or reserved"},
		{"param_same_as_set", "fari 2\nset s \"a\"\nrefrain f(s)\nreturn s\nend\n" + ok, "duplicate or reserved"},
		{"too_many_params", "fari 2\nrefrain f(a1,a2,a3,a4,a5,a6,a7,a8,a9,a10,a11,a12,a13,a14,a15,a16,a17)\nreturn a1\nend\n" + ok, "at most 16"},
		{"arity_few", "fari 2\nrefrain f(a, b)\nreturn a\nend\nx = f(1)\n" + ok, "expects 2"},
		{"arity_many", "fari 2\nrefrain f(a)\nreturn a\nend\nx = f(1, 2)\n" + ok, "expects 1"},
		{"trailing_comma", "fari 2\nrefrain f(a)\nreturn a\nend\nx = f(1,)\n" + ok, "unexpected"},
		{"unknown_refrain", "fari 2\nx = nope(1)\n" + ok, "unknown refrain"},
		{"missing_end_refrain", "fari 2\nrefrain f()\nreturn 1\n", "missing end"},

		// Mutual recursion & forward calls.
		{"mutual_recursion", "fari 2\nrefrain a(x) depth 4\nif x == 0\nreturn 0\nend\nreturn b(x minus 1)\nend\nrefrain b(x) depth 4\nif x == 0\nreturn 0\nend\nreturn a(x minus 1)\nend\n" + ok, "mutual recursion"},
		{"forward_call", "fari 2\nrefrain a(x)\nreturn b(x)\nend\nrefrain b(x)\nreturn x\nend\n" + ok, "mutual recursion"},

		// Depth & base-case checks.
		{"self_no_depth", "fari 2\nrefrain f(x)\nif x == 0\nreturn 0\nend\nreturn f(x minus 1)\nend\n" + ok, "requires depth"},
		{"depth_zero", "fari 2\nrefrain f(x) depth 0\nif x == 0\nreturn 0\nend\nreturn f(x)\nend\n" + ok, "1 to 4096"},
		{"depth_over_max", "fari 2\nrefrain f(x) depth 4097\nif x == 0\nreturn 0\nend\nreturn f(x)\nend\n" + ok, "1 to 4096"},
		{"depth_non_literal", "fari 2\nrefrain f(x) depth n\nreturn x\nend\n" + ok, "expected 'depth N'"},
		{"depth_unit", "fari 2\nrefrain f(x) depth 4s\nreturn x\nend\n" + ok, "1 to 4096"},
		{"depth_non_recursive", "fari 2\nrefrain f(x) depth 4\nreturn x\nend\n" + ok, "depth is only valid on a recursive refrain"},
		{"no_base_case", "fari 2\nrefrain f(x) depth 4\nreturn f(x)\nend\n" + ok, "no base-case"},
		{"no_base_case_recourse_only", "fari 2\nrefrain f(x) depth 4\nreturn f(x)\nrecourse\nreturn 0\nend\n" + ok, "no base-case"},
		{"no_base_case_cond_self", "fari 2\nrefrain f(x) depth 4\nif f(x) == 0\nreturn 0\nend\nreturn f(x)\nend\n" + ok, "no base-case"},
		{"no_base_case_match", "fari 2\nrefrain f(x) depth 4\nmatch x\n_ -> return f(x)\nend\nend\n" + ok, "no base-case"},

		// Return & termination checks.
		{"empty_refrain", "fari 2\nrefrain f()\nend\n" + ok, "empty refrain"},
		{"empty_refrain_with_recourse", "fari 2\nrefrain f()\nrecourse\nreturn 1\nend\n" + ok, "empty refrain"},
		{"missing_return_plain", "fari 2\nrefrain f(x)\ny = x\nend\n" + ok, "without returning"},
		{"missing_return_if_no_else", "fari 2\nrefrain f(x)\nif x == 0\nreturn 1\nend\nend\n" + ok, "without returning"},
		{"missing_return_if_else", "fari 2\nrefrain f(x)\nif x == 0\nreturn 1\nelse\nrest\nend\nend\n" + ok, "without returning"},
		{"missing_return_repeat_break", "fari 2\nrefrain f(x)\nrepeat 2\nif x == 0\nbreak\nend\nreturn 1\nend\nend\n" + ok, "without returning"},
		{"missing_return_match", "fari 2\nrefrain f(x)\nmatch x\n0 -> return 1\n_ -> rest\nend\nend\n" + ok, "without returning"},
		{"missing_return_encore", "fari 2\nrefrain f(x)\nencore 1\nrest\nend\nend\n" + ok, "without returning"},
		{"missing_return_encore_rec", "fari 2\nrefrain f(x)\nencore 1\nreturn 1\nrecourse\nrest\nend\nend\n" + ok, "without returning"},
		{"missing_return_recourse", "fari 2\nrefrain f(x)\nreturn 1\nrecourse\nrest\nend\n" + ok, "without returning"},
		{"return_outside", "fari 2\nreturn 1\n" + ok, "only allowed inside a refrain"},
		{"return_no_expr", "fari 2\nrefrain f()\nreturn\nend\n" + ok, "requires a value expression"},
		{"return_match_bind", "fari 2\nrefrain f(x)\ny = match x\n_ -> return 1\nend\nreturn y\nend\n" + ok, "unexpected keyword \"return\""},
		{"fail_unless_not_term", "fari 2\nrefrain f(x)\nfail \"no\" unless x == 1\nend\n" + ok, "without returning"},

		// Purity checks.
		{"pure_send", "fari 2\nrefrain f()\nq = a <say> \"hi\"\nreturn 1\nend\n" + ok, "frame sends are not allowed"},
		{"pure_part_send", "fari 2\nrefrain f()\nq = a <part> \"hi\"\nreturn 1\nend\n" + ok, "frame sends are not allowed"},
		{"pure_send_in_recourse", "fari 2\nrefrain f()\nreturn 1\nrecourse\nq = a <say> \"hi\"\nreturn 2\nend\n" + ok, "frame sends are not allowed"},
		{"pure_part_in_recourse", "fari 2\nrefrain f()\nreturn 1\nrecourse\nq = a <part> \"hi\"\nreturn 2\nend\n" + ok, "frame sends are not allowed"},
		{"pure_send_in_encore", "fari 2\nrefrain f()\nencore 1\nq = a <say> \"hi\"\nreturn 1\nend\nend\n" + ok, "frame sends are not allowed"},
		{"pure_ruling", "fari 2\nrefrain f()\ngrant \"x\"\nreturn 1\nend\n" + ok, "rulings are not allowed"},
		{"pure_recourse_ladder", "fari 2\nrefrain f()\nrecourse \"a\", \"b\"\nreturn 1\nend\n" + ok, "recourse ladders are not allowed"},
		{"pure_serve", "fari 2\nrefrain f(x)\nserve /out $x\nreturn 1\nend\n" + ok, "serve is not allowed"},
		{"pure_remember", "fari 2\nrefrain f(x)\nremember $x $x 0.5\nreturn 1\nend\n" + ok, "remember is not allowed"},
		{"pure_recalled", "fari 2\nrefrain f(x)\nif recalled $x $x 0.5\nreturn 1\nend\nreturn 0\nend\n" + ok, "if recalled is not allowed"},
		{"pure_recent", "fari 2\nmemory m\ncodec gorilla\nretain 4\npersist\nend\nrefrain f()\nfor o d in m last 2\nrest\nend\nreturn 1\nend\n" + ok, "for ... in last is not allowed"},
		{"pure_memory_decl", "fari 2\nrefrain f()\nmemory m\nreturn 1\nend\n" + ok, "memory declarations are not allowed"},
		{"pure_actor_spawn", "fari 2\nrefrain f()\nspawn ada\nreturn 1\nend\n" + ok, "actor operation \"spawn\""},
		{"pure_actor_await", "fari 2\nrefrain f()\nawait r all within 1s\nreturn 1\nend\n" + ok, "actor operation \"await\""},

		// Scoping & placement.
		{"scope_outer_input", "fari 2\ninput x 1\nrefrain f()\nreturn x\nend\n" + ok, "unknown payload"},
		{"scope_later_set", "fari 2\nrefrain f(x)\nif x in s\nreturn 1\nend\nreturn 0\nend\nset s \"a\"\n" + ok, "unknown set"},
		{"scope_recourse_body_local", "fari 2\nrefrain f(x)\ny = x plus 1\nreturn y\nrecourse\nreturn y\nend\n" + ok, "unknown payload"},
		{"scope_recourse_err_param", "fari 2\nrefrain f(err)\nreturn err\nrecourse as err\nreturn err\nend\n" + ok, "duplicate or reserved"},
		{"scope_recourse_err_name", "fari 2\nrefrain f(x)\nreturn x\nrecourse as f\nreturn f\nend\n" + ok, "duplicate or reserved"},
		{"place_after_stmt", "fari 2\nx = 1\nrefrain f()\nreturn 1\nend\n" + ok, "top level before body"},
		{"place_in_if", "fari 2\nif 1 == 1\nrefrain f()\nreturn 1\nend\nend\n" + ok, "top level before body"},
		{"place_in_decision", "fari 2\ndecision d\nrefrain f()\nreturn 1\nend\ngrant true\nend\n", "top level before body"},
		{"place_after_decision", "fari 2\ndecision d\ngrant true\nend\nrefrain f()\nreturn 1\nend\n", "top level before body"},
		{"place_nested_refrain", "fari 2\nrefrain f()\nrefrain g()\nreturn 1\nend\nreturn 1\nend\n" + ok, "nested refrain"},
		{"place_actor_program", "fari 2\nrefrain f()\nreturn 1\nend\nwhen a receives m\nreply \"ok\"\nend\n", "not yet supported in actor"},
		{"decision_in_refrain", "fari 2\nrefrain f()\ndecision d\ngrant true\nend\nreturn 1\nend\n" + ok, "only allowed at top level"},
		{"decision_in_encore", "fari 2\nencore 1\ndecision d\ngrant true\nend\n" + ok, "only allowed at top level"},
		{"dup_refrain_recourse", "fari 2\nrefrain f()\nreturn 1\nrecourse\nreturn 2\nrecourse\nreturn 3\nend\n" + ok, "duplicate recourse"},

		// Unit-kind checks.
		{"kind_internal_uncalled", "fari 2\nrefrain f()\nreturn 4% plus 90s\nend\n" + ok, "cannot combine percent and duration"},
		{"kind_call_mismatch", "fari 2\nrefrain inc(x)\nreturn x plus 1\nend\ny = inc(5s)\n" + ok, "cannot combine duration and plain"},
		{"kind_poly_backoff_mismatch", "fari 2\nrefrain bo(r, fl, n) depth 4\nif n == 0 or r <= fl\nreturn r\nend\nreturn bo(50 percent of r, fl, n minus 1)\nend\ny = bo(100ms, 10, 2)\n" + ok, "cannot compare duration and plain"},
		{"kind_self_arg_mismatch", "fari 2\nrefrain f(x) depth 4\nif x == 0\nreturn 0\nend\nreturn f(1s)\nend\ny = f(2)\n" + ok, "expected plain number"},
		{"kind_return_mismatch", "fari 2\nrefrain f(x)\nif x == 0\nreturn 0\nend\nreturn \"hi\"\nend\n" + ok, "incompatible kinds"},
		{"kind_2pass_self_ret", "fari 2\nrefrain f(x) depth 4\nif x == 0\nreturn \"a\"\nend\nsub = f(x minus 1)\ny = sub plus 1\nreturn \"b\"\nend\n" + ok, "cannot use text"},
		{"kind_2pass_self_arg_from_ret", "fari 2\nrefrain f(x) depth 4\nif x == 0\nreturn \"a\"\nend\nreturn f(f(x minus 1))\nend\ny = f(1)\n" + ok, "mixes kinds"},
		{"kind_2pass_self_arg_callsite", "fari 2\nrefrain f(x, flag) depth 4\nif flag == 0\nreturn \"a\"\nend\nreturn f(f(x, 0), 0)\nend\ny = f(1, 1)\n" + ok, "expected plain number"},
		{"kind_untagged_self_conflict", "fari 2\nrefrain f(x) depth 4\nif x == 0\nreturn 0\nend\nif x == 1\nreturn f(1)\nend\nreturn f(\"hi\")\nend\n" + ok, "mixes kinds"},
		{"kind_transitive_mismatch", "fari 2\nrefrain g(x)\nreturn x plus 1\nend\nrefrain f(x)\nreturn g(x)\nend\ny = f(5s)\n" + ok, "cannot combine duration and plain"},
		{"kind_set_on_num", "fari 2\nset s \"a\"\nrefrain f(x)\nif x in s\nreturn 1\nend\nreturn 0\nend\ny = f(3)\n" + ok, "cannot inspect plain"},
		{"kind_fail_bool", "fari 2\nrefrain f(x)\nfail x\nend\ny = f(true)\n" + ok, "fail requires text, not bool"},

		// Work budget checks.
		{"work_uncalled_linear", "fari 2\nrefrain f(x) depth 1025\nif x == 0\nreturn 0\nend\ny = x minus 1\nreturn f(y)\nend\n" + ok, "expanded work exceeds 4096"},
		{"work_branching", "fari 2\nrefrain fib(x) depth 12\nif x <= 1\nreturn x\nend\nreturn fib(x minus 1) plus fib(x minus 2)\nend\n" + ok, "expanded work exceeds 4096"},
		{"work_branching_overflow", "fari 2\nrefrain fib(x) depth 200\nif x <= 1\nreturn x\nend\nreturn fib(x minus 1) plus fib(x minus 2)\nend\n" + ok, "expanded work exceeds 4096"},
		{"work_branching_3way", "fari 2\nrefrain tri(x) depth 8\nif x == 0\nreturn 0\nend\nreturn tri(x) plus tri(x) plus tri(x)\nend\n" + ok, "expanded work exceeds 4096"},
		{"work_multi_call", "fari 2\nrefrain f(x) depth 800\nif x == 0\nreturn 0\nend\nreturn f(x minus 1)\nend\na = f(1)\nb = f(1)\n" + ok, "expanded work exceeds 4096"},
		{"work_in_repeat", "fari 2\nrefrain f(x) depth 200\nif x == 0\nreturn 0\nend\nreturn f(x minus 1)\nend\nrepeat 7\na = f(1)\nend\n" + ok, "expanded work exceeds 4096"},
		{"work_in_encore", "fari 2\nrefrain f(x) depth 200\nif x == 0\nreturn 0\nend\nreturn f(x minus 1)\nend\nencore 6\na = f(1)\nend\n" + ok, "expanded work exceeds 4096"},
		{"work_transitive", "fari 2\nrefrain g(x) depth 700\nif x == 0\nreturn 0\nend\nreturn g(x minus 1)\nend\nrefrain f(x) depth 2\nif x == 0\nreturn 0\nend\ny = g(x)\nreturn f(x minus 1)\nend\n" + ok, "expanded work exceeds 4096"},

		// encore checks.
		{"encore_zero", "fari 2\nencore 0\nrest\nend\n" + ok, "1 to 256"},
		{"encore_over", "fari 2\nencore 257\nrest\nend\n" + ok, "1 to 256"},
		{"encore_non_lit", "fari 2\nencore n\nrest\nend\n" + ok, "expected encore N"},
		{"encore_missing_n", "fari 2\nencore\nrest\nend\n" + ok, "expected encore N"},
		{"encore_unit", "fari 2\nencore 2s\nrest\nend\n" + ok, "1 to 256"},
		{"encore_extra", "fari 2\nencore 1 2\nrest\nend\n" + ok, "expected encore N"},
		{"encore_empty", "fari 2\nencore 1\nend\n" + ok, "empty encore"},
		{"encore_empty_before_rec", "fari 2\nencore 1\nrecourse\nrest\nend\n" + ok, "empty encore"},
		{"encore_empty_rec", "fari 2\nencore 1\nrest\nrecourse\nend\n" + ok, "empty recourse"},
		{"encore_dup_rec", "fari 2\nencore 1\nrest\nrecourse\nrest\nrecourse\nrest\nend\n" + ok, "duplicate recourse"},
		{"encore_missing_end", "fari 2\nencore 1\nrest\n", "missing end"},
		{"encore_open_before", "fari 2\np = a <part> \"hi\"\nencore 1\nrest\nend\n" + ok, "finish streams before encore"},
		{"encore_open_inside", "fari 2\nencore 1\np = a <part> \"hi\"\nend\n" + ok, "finish streams inside encore"},
		{"encore_open_rec", "fari 2\nencore 1\nrest\nrecourse\np = a <part> \"hi\"\nend\n" + ok, "finish streams inside encore"},
		{"encore_outer_clarify", "fari 2\ns = a <say> \"hi\"\nq = b <which> @s\nencore 1\nr = a <clarify> \"because\" @q\nend\n" + ok, "only questions created"},
		{"encore_serve", "fari 2\nq = a <say> \"hi\"\nencore 1\nserve /x $q\nend\n", "serve is not allowed inside encore"},
		{"encore_serve_unless", "fari 2\nq = a <say> \"hi\"\nencore 1\nserve /x $q unless 1 == 2\nend\n", "serve is not allowed inside encore"},
		{"encore_break_no_loop", "fari 2\nencore 1\nbreak\nend\n" + ok, "break requires a loop"},
		{"encore_rec_break_no_loop", "fari 2\nencore 1\nrest\nrecourse\nbreak\nend\n" + ok, "break requires a loop"},
		{"encore_work_over", "fari 2\nencore 256\n" + strings.Repeat("rest\n", 16) + "end\n" + ok, "expanded work exceeds 4096"},

		// fari 1 rejects new words.
		{"v1_refrain", "fari 1\nrefrain f()\nreturn 1\nend\nq = a <say> <01>\n", "expected"},
		{"v1_encore", "fari 1\nencore 1\nq = a <say> <01>\nend\n", "expected"},
		{"v1_return", "fari 1\nreturn 1\nq = a <say> <01>\n", "expected"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %q", tc.want, err.Error())
			}
		})
	}
}

func TestTier2RefrainWorkBoundaryAndBacktrack(t *testing.T) {
	// 4 statements * depth 1024 = 4096 (exact fit).
	exact := `fari 2
refrain f(x) depth 1024
    if x == 0
        return 0
    end
    y = x minus 1
    return f(y)
end
grant "ok"
`
	if _, err := Compile([]byte(exact)); err != nil {
		t.Fatalf("expected exact 4096-work refrain to compile, got %v", err)
	}
	over := strings.Replace(exact, "depth 1024", "depth 1025", 1)
	if _, err := Compile([]byte(over)); err == nil || !strings.Contains(err.Error(), "expanded work exceeds 4096") {
		t.Fatalf("expected 4100-work refrain to fail, got %v", err)
	}
	// Backtracking in parsePrimaryCond must not double-charge a refrain call's work (3*800 = 2400 <= 4096, 2*2400 = 4800 > 4096).
	backtrack := `fari 2
refrain big(x) depth 800
    if x == 0
        return 1
    end
    return big(x minus 1)
end
if (big(0) == 1 and 1 == 1)
    grant "ok"
else
    deny "no"
end
`
	if _, err := Compile([]byte(backtrack)); err != nil {
		t.Fatalf("expected parenthesized cond with refrain call to avoid double-charging work, got %v", err)
	}
	// Verify spec example work totals (docs/fari2.md §6.6: backoff=96, count_allowed=144).
	backoffSrc := `fari 2
input budget 100
input steps 3
refrain backoff(remaining, left) depth 16
    if left == 0 or remaining <= 10
        return remaining
    end
    half = 50 percent of remaining
    next = left minus 1
    out = backoff(half, next)
    return out
end
f = backoff(budget, steps)
grant "ok"
`
	cb, err := parseSource([]byte(backoffSrc))
	if err != nil {
		t.Fatalf("parseSource(backoff): %v", err)
	}
	if got := extractRefrains(cb.ir)[0].totalWork; got != 96 {
		t.Fatalf("backoff totalWork = %d, want 96", got)
	}
	countSrc := `fari 2
input tags "scout lint"
set allow "scout lint"
refrain count_allowed(items) depth 16
    head = first of items
    if empty head
        return 0
    end
    tail = after items
    sub = count_allowed(tail)
    if head in allow
        total = sub plus 1
        return total
    end
    return sub
end
m = count_allowed(tags)
grant "ok"
`
	cc, err := parseSource([]byte(countSrc))
	if err != nil {
		t.Fatalf("parseSource(count_allowed): %v", err)
	}
	if got := extractRefrains(cc.ir)[0].totalWork; got != 144 {
		t.Fatalf("count_allowed totalWork = %d, want 144", got)
	}
	// Branching recursion boundary: k=2, bodyWork=4 (3 stmts + 1 extra self-call); depth 10 -> 4092 <= 4096, depth 11 -> 8188 > 4096.
	fibSrc := `fari 2
refrain fib(x) depth 10
    if x <= 1
        return x
    end
    return fib(x minus 1) plus fib(x minus 2)
end
grant "ok"
`
	if cf, err := parseSource([]byte(fibSrc)); err != nil {
		t.Fatalf("expected fib depth 10 (4092 work) to compile, got %v", err)
	} else if got := extractRefrains(cf.ir)[0].totalWork; got != 4092 {
		t.Fatalf("fib depth 10 totalWork = %d, want 4092", got)
	}
	fibOver := strings.Replace(fibSrc, "depth 10", "depth 11", 1)
	if _, err := Compile([]byte(fibOver)); err == nil || !strings.Contains(err.Error(), "expanded work exceeds 4096") {
		t.Fatalf("expected fib depth 11 (8188 work) to fail, got %v", err)
	}
	// Verify -route mode works safely when refrain/encore are present (forces non-direct evaluation).
	routeSrc := `fari 2
input x "ok"
refrain wrap(s)
    return s
end
w = wrap(x)
encore 1
    rest
end
f = a <say> $w
serve /out $f
`
	if _, err := CompileGoLibrary([]byte(routeSrc), GoLibraryOptions{Package: "policy", Function: "RouteRef", Route: "/out"}); err != nil {
		t.Fatalf("CompileGoLibrary(-route) with refrain+encore failed: %v", err)
	}
}

func TestTier2RefrainAndEncoreRuntime(t *testing.T) {
	ladderSrc, err := os.ReadFile(filepath.Join("..", "..", "examples", "fari2", "ladder.fari"))
	if err != nil {
		t.Fatal(err)
	}

	progs := []struct {
		file string
		fn   string
		src  string
	}{
		{
			file: "ladder.go",
			fn:   "Ladder",
			src:  string(ladderSrc),
		},
		{
			file: "multi.go",
			fn:   "Multi",
			src: `fari 2
input x 5
set good "alpha beta"
refrain zero()
    return 0
end
refrain add(a, b)
    return a plus b
end
phrases tags "hi there"
refrain shadow(x)
    return add(x, 10)
end
refrain sum16(a1,a2,a3,a4,a5,a6,a7,a8,a9,a10,a11,a12,a13,a14,a15,a16)
    return a1 plus a2 plus a3 plus a4 plus a5 plus a6 plus a7 plus a8 plus a9 plus a10 plus a11 plus a12 plus a13 plus a14 plus a15 plus a16
end
refrain classify(w)
    if w in good or w contains tags
        return "yes"
    end
    return "no"
end
s = add(add(zero(), 2), shadow(x))
six = sum16(1,1,1,1,1,1,1,1,1,1,1,1,1,1,1,1)
if (s == 17 and six == 16 and classify("alpha") == "yes" and classify("say hi there") == "yes" and classify("nope") == "no")
    grant "all-ok"
else
    deny "mismatch"
end
`,
		},
		{
			file: "poly.go",
			fn:   "Poly",
			src: `fari 2
input kind "plain"
input dur 100ms
refrain bo(rem, fl, left) depth 16
    if left == 0 or rem <= fl
        return rem
    end
    half = 50 percent of rem
    return bo(half, fl, left minus 1)
end
refrain id(v)
    match v
        _ -> return v
    end
end
refrain safe_div(a, b)
    match b
        0 -> fail "div0"
        _ -> return a divided by b
    recourse as e
        return 99
    end
end
p = bo(100, 10, 3)
d = bo(dur, 20ms, 5)
b = id(true)
t = id("ok")
q1 = safe_div(10, 2)
q2 = safe_div(10, 0)
if kind == "plain" and p == 12 and b == true and t == "ok" and q1 == 5 and q2 == 99
    grant "plain-ok"
else
    if kind == "dur" and d == 12ms
        grant "dur-ok"
    else
        deny "bad"
    end
end
`,
		},
		{
			file: "count.go",
			fn:   "CountAllowed",
			src: `fari 2
input tags "scout lint triage"
set allow "scout lint index triage"
refrain count_allowed(items) depth 16
    head = first of items
    if empty head
        return 0
    end
    tail = after items
    sub = count_allowed(tail)
    if head in allow
        total = sub plus 1
        return total
    end
    return sub
end
matched = count_allowed(tags)
if matched >= 2
    grant "enough"
else
    deny "few"
end
`,
		},
		{
			file: "depth.go",
			fn:   "Depth",
			src: `fari 2
input mode "raw"
input n 1
refrain down(x) depth 1
    if x == 0
        return 0
    end
    return down(x minus 1)
end
refrain with_rec(x) depth 1
    if x == 0
        return "zero"
    end
    if x == 9
        fail "boom"
    end
    return with_rec(x minus 1)
recourse as err
    return err
end
if mode == "raw"
    v = down(n)
    if v == 0
        grant "zero"
    else
        deny "other"
    end
else
    if mode == "inline"
        v = down(n) recourse 77
        if v == 77
            grant "caught-77"
        else
            grant "zero"
        end
    else
        r = with_rec(n)
        grant r
    end
end
recourse as err
    deny because err
end
`,
		},
		{
			file: "dec.go",
			fn:   "Run",
			src: `fari 2
set allow "go run"
refrain is_ok(w)
    if w in allow
        return true
    end
    return false
end
decision check_word
    input w "go"
    grant is_ok(w)
end
decision check_trimmed
    input w "  RUN  "
    c = lower trim w
    grant is_ok(c)
end
`,
		},
		{
			file: "encore.go",
			fn:   "Encore",
			src: `fari 2
input mode "ok"
input empty_str ""
refrain down(x) depth 1
    if x == 0
        return 0
    end
    return down(x minus 1)
end
refrain try_ret(fail_it)
    encore 2
        if fail_it == 1
            fail "no"
        end
        return "ret-ok"
    recourse as e
        return e
    end
end
refrain try_ret_outer(fail_it)
    encore 1
        if fail_it == 1
            fail "outer-boom"
        end
        return "fast"
    end
recourse as e
    return e
end
if mode == "ok"
    encore 3
        recourse "try"
    end
    grant "done"
else
    if mode == "exhaust_prop"
        encore 3
            recourse "try"
            fail "boom"
        end
        grant "never"
    else
        if mode == "exhaust_rec"
            encore 2
                recourse "try"
                fail "boom"
            recourse as err
                deny because err
            end
        else
            if mode == "exhaust_depth"
                encore 2
                    recourse "try"
                    z = down(1)
                recourse as err
                    deny because err
                end
            else
                if mode == "fatal_empty"
                    encore 3
                        recourse "try"
                        q = a <say> $empty_str
                    recourse as err
                        deny because err
                    end
                else
                    if mode == "break_outer"
                        repeat 5
                            recourse "iter"
                            encore 2
                                recourse "try"
                                break
                            end
                        end
                        grant "broke"
                    else
                        if mode == "break_inner"
                            repeat 2
                                recourse "outer"
                                encore 1
                                    repeat 3
                                        recourse "inner"
                                        break
                                    end
                                end
                            end
                            grant "inner-ok"
                        else
                            if mode == "in_refrain"
                                a1 = try_ret(0)
                                a2 = try_ret(1)
                                a3 = try_ret_outer(0)
                                a4 = try_ret_outer(1)
                                if a1 == "ret-ok" and a2 == "no" and a3 == "fast" and a4 == "outer-boom"
                                    grant "ref-ok"
                                else
                                    deny "ref-bad"
                                end
                            else
                                if mode == "max256"
                                    encore 256
                                        recourse "t"
                                        fail "end"
                                    recourse
                                        deny "257"
                                    end
                                else
                                    if mode == "serve_in_rec"
                                        encore 1
                                            u = a <say> "hi"
                                            q = b <which> @u
                                            r = a <clarify> "ok" @q
                                            fail "retry-fail"
                                        recourse
                                            s = a <say> "fallback"
                                            serve /out $s
                                        end
                                        grant "served"
                                    else
                                        deny "unknown"
                                    end
                                end
                            end
                        end
                    end
                end
            end
        end
    end
end
`,
		},
	}

	sources := make(map[string][]byte, len(progs))
	for _, p := range progs {
		if _, err := Compile([]byte(p.src)); err != nil {
			t.Fatalf("Compile(%s) failed: %v", p.file, err)
		}
		goSrc, err := CompileGoLibrary([]byte(p.src), GoLibraryOptions{Package: "policy", Function: p.fn})
		if err != nil {
			t.Fatalf("CompileGoLibrary(%s) failed: %v", p.file, err)
		}
		sources[p.file] = goSrc
	}

	testSrc := fmt.Sprintf(`package t2nums

import (
	"strings"
	"testing"

	"example.org/t2nums/policy"
)

func TestAll(t *testing.T) {
	// Ladder example.
	r, err := policy.Ladder(policy.DefaultLadderInput())
	if err != nil || r.Ruling != "grant" || r.Value != "flash-next" || len(r.Recourse) != 2 {
		t.Fatalf("ladder default: r=%%+v err=%%v", r, err)
	}
	in := policy.DefaultLadderInput()
	in.Mode = "dry"
	r, err = policy.Ladder(in)
	if err != nil || r.Ruling != "defer" || r.Value != "flash-next" {
		t.Fatalf("ladder dry: r=%%+v err=%%v", r, err)
	}
	for _, empty := range []string{"", "   ", "broken-a degraded-b unknown"} {
		r, err = policy.Ladder(policy.LadderInput{Ladder: empty, Mode: "auto"})
		if err != nil || r.Ruling != "deny" || len(r.Recourse) != 1 || r.Recourse[0] != "human-review" {
			t.Fatalf("ladder %%q: r=%%+v err=%%v", empty, r, err)
		}
	}
	// 15 unavailable + 1 valid -> 16th call matches (depth 16 == max).
	ok16 := strings.Repeat("broken-a ", 15) + "pro-next"
	r, err = policy.Ladder(policy.LadderInput{Ladder: ok16, Mode: "auto"})
	if err != nil || r.Ruling != "grant" || r.Value != "pro-next" {
		t.Fatalf("ladder 16: r=%%+v err=%%v", r, err)
	}
	// 16 unavailable + 1 valid -> 17th call exceeds depth 16.
	bad17 := strings.Repeat("broken-a ", 16) + "pro-next"
	if _, err = policy.Ladder(policy.LadderInput{Ladder: bad17, Mode: "auto"}); err == nil || err.Error() != "refrain pick_first exceeded depth 16" {
		t.Fatalf("ladder 17: want depth error, got %%v", err)
	}

	// Multi-call, arity, shadow, interleaved sets.
	rm, err := policy.Multi(policy.DefaultMultiInput())
	if err != nil || rm.Ruling != "grant" || rm.Value != "all-ok" {
		t.Fatalf("multi: %%+v %%v", rm, err)
	}

	// Polymorphic unit kinds.
	rp, err := policy.Poly(policy.DefaultPolyInput())
	if err != nil || rp.Ruling != "grant" || rp.Value != "plain-ok" {
		t.Fatalf("poly plain: %%+v %%v", rp, err)
	}
	rp, err = policy.Poly(policy.PolyInput{Kind: "dur", Dur: 100})
	if err != nil || rp.Ruling != "grant" || rp.Value != "dur-ok" {
		t.Fatalf("poly dur: %%+v %%v", rp, err)
	}

	// count_allowed list walk.
	rc, err := policy.CountAllowed(policy.DefaultCountAllowedInput())
	if err != nil || rc.Ruling != "grant" {
		t.Fatalf("count default: %%+v %%v", rc, err)
	}
	for _, s := range []string{"", "   ", "scout unknown"} {
		rc, err = policy.CountAllowed(policy.CountAllowedInput{Tags: s})
		if err != nil || rc.Ruling != "deny" {
			t.Fatalf("count %%q: %%+v %%v", s, rc, err)
		}
	}
	if _, err = policy.CountAllowed(policy.CountAllowedInput{Tags: strings.Repeat("scout ", 16)}); err == nil || err.Error() != "refrain count_allowed exceeded depth 16" {
		t.Fatalf("count 16 items (17 calls incl empty): want depth error, got %%v", err)
	}
	if rc, err = policy.CountAllowed(policy.CountAllowedInput{Tags: strings.Repeat("scout ", 15)}); err != nil || rc.Ruling != "grant" {
		t.Fatalf("count 15 items (16 calls): %%+v %%v", rc, err)
	}

	// Depth 1 & recourse.
	rd, err := policy.Depth(policy.DepthInput{Mode: "raw", N: 0})
	if err != nil || rd.Ruling != "grant" || rd.Value != "zero" {
		t.Fatalf("depth raw 0: %%+v %%v", rd, err)
	}
	rd, err = policy.Depth(policy.DepthInput{Mode: "raw", N: 1})
	if err != nil || rd.Ruling != "deny" || rd.Reason != "refrain down exceeded depth 1" {
		t.Fatalf("depth raw 1: %%+v %%v", rd, err)
	}
	rd, err = policy.Depth(policy.DepthInput{Mode: "inline", N: 1})
	if err != nil || rd.Ruling != "grant" || rd.Value != "caught-77" {
		t.Fatalf("depth inline 1: %%+v %%v", rd, err)
	}
	rd, err = policy.Depth(policy.DepthInput{Mode: "rec", N: 9})
	if err != nil || rd.Ruling != "grant" || rd.Value != "boom" {
		t.Fatalf("depth rec fail: %%+v %%v", rd, err)
	}
	rd, err = policy.Depth(policy.DepthInput{Mode: "rec", N: 1})
	if err != nil || rd.Ruling != "grant" || rd.Value != "refrain with_rec exceeded depth 1" {
		t.Fatalf("depth rec 1 (depth-1 caller catches depth-2): %%+v %%v", rd, err)
	}

	// Multi-decision with shared refrain returning bool.
	dc, err := policy.CheckWord(policy.CheckWordInput{W: "run"})
	if err != nil || dc.Ruling != "grant" || !dc.Value {
		t.Fatalf("check_word: %%+v %%v", dc, err)
	}
	dt, err := policy.CheckTrimmed(policy.CheckTrimmedInput{W: "  NO  "})
	if err != nil || dt.Ruling != "grant" || dt.Value {
		t.Fatalf("check_trimmed: %%+v %%v", dt, err)
	}

	// Encore behaviors.
	re, err := policy.Encore(policy.EncoreInput{Mode: "ok"})
	if err != nil || re.Ruling != "grant" || len(re.Recourse) != 1 {
		t.Fatalf("encore ok: %%+v %%v", re, err)
	}
	if _, err = policy.Encore(policy.EncoreInput{Mode: "exhaust_prop"}); err == nil || err.Error() != "boom" {
		t.Fatalf("encore exhaust_prop: got %%v", err)
	}
	re, err = policy.Encore(policy.EncoreInput{Mode: "exhaust_rec"})
	if err != nil || re.Ruling != "deny" || re.Reason != "boom" || len(re.Recourse) != 3 {
		t.Fatalf("encore exhaust_rec: %%+v %%v", re, err)
	}
	re, err = policy.Encore(policy.EncoreInput{Mode: "exhaust_depth"})
	if err != nil || re.Ruling != "deny" || re.Reason != "refrain down exceeded depth 1" || len(re.Recourse) != 3 {
		t.Fatalf("encore exhaust_depth: %%+v %%v", re, err)
	}
	if _, err = policy.Encore(policy.EncoreInput{Mode: "fatal_empty"}); err == nil || !strings.Contains(err.Error(), "empty utterance") {
		t.Fatalf("encore fatal_empty: got %%v", err)
	}
	re, err = policy.Encore(policy.EncoreInput{Mode: "break_outer"})
	if err != nil || re.Ruling != "grant" || len(re.Recourse) != 2 {
		t.Fatalf("encore break_outer: %%+v %%v", re, err)
	}
	re, err = policy.Encore(policy.EncoreInput{Mode: "break_inner"})
	if err != nil || re.Ruling != "grant" || len(re.Recourse) != 4 {
		t.Fatalf("encore break_inner: %%+v %%v", re, err)
	}
	re, err = policy.Encore(policy.EncoreInput{Mode: "in_refrain"})
	if err != nil || re.Ruling != "grant" || re.Value != "ref-ok" {
		t.Fatalf("encore in_refrain: %%+v %%v", re, err)
	}
	re, err = policy.Encore(policy.EncoreInput{Mode: "max256"})
	if err != nil || re.Ruling != "deny" || re.Value != "257" || len(re.Recourse) != 257 {
		t.Fatalf("encore max256: %%+v %%v", re, err)
	}
	re, err = policy.Encore(policy.EncoreInput{Mode: "serve_in_rec"})
	if err != nil || re.Ruling != "grant" || re.Out != "fallback" {
		t.Fatalf("encore serve_in_rec: %%+v %%v", re, err)
	}
}
`)
	runTempGoTest(t, sources, testSrc)

	// Also verify generated Go passes go vet (including unreachable check).
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "policy")
	if err := os.Mkdir(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/t2refvet\n\ngo 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, content := range sources {
		if err := os.WriteFile(filepath.Join(pkgDir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "vet", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet on generated Go failed: %v\n%s", err, out)
	}
}
