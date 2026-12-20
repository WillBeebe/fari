package compiler

import (
	"fmt"
	"strings"
	"testing"
)

func TestRefrainPurityPolicy(t *testing.T) {
	for _, op := range strings.Fields("migrate spawn supervisor send reply resume when await abstain tally pause") {
		want := fmt.Sprintf("line 42: actor operation %q is not allowed inside a refrain", op)
		for _, suffix := range []string{"", " x", "\tx"} {
			if got := rejectRefrainImpureHead(line{42, op + suffix}); fmt.Sprint(got) != want {
				t.Errorf("%q got %v, want %s", op+suffix, got, want)
			}
		}
		if err := rejectRefrainImpureHead(line{42, op + "_more = 0"}); err != nil {
			t.Error(err)
		}
	}
	for _, head := range []string{"", "if recalled_more", "imprévu", strings.Repeat("x", 100)} {
		if err := rejectRefrainImpureHead(line{42, head}); err != nil {
			t.Errorf("premature rejection of %q: %v", head, err)
		}
	}
	for _, op := range strings.Fields("rest bind match_bind match_stmt if else end repeat break expect fail encore return") {
		if err := checkRefrainPureInstr(&instruction{op: op}); err != nil {
			t.Error(err)
		}
	}
	for _, tc := range []struct{ op, message string }{
		{"if", "if recalled is not allowed inside a refrain"},
		{"send", "frame sends are not allowed inside a refrain"},
		{"memory", "memory declarations are not allowed inside a refrain"},
		{"serve", "serve is not allowed inside a refrain"},
		{"remember", "remember is not allowed inside a refrain"},
		{"recent", "for ... in last is not allowed inside a refrain"},
		{"ruling", "rulings are not allowed inside a refrain"},
		{"recourse_ladder", "recourse ladders are not allowed inside a refrain"},
		{"decision", "decision blocks are not allowed inside a refrain"},
		{"refrain", "nested refrain declarations are not allowed"},
		{"future", `operation "future" is not allowed inside a refrain`},
	} {
		ins := &instruction{line: line{num: 42}, op: tc.op, threshold: "1"}
		want := "line 42: " + tc.message
		if got := checkRefrainPureInstr(ins); fmt.Sprint(got) != want {
			t.Errorf("parsed %q got %v, want %s", tc.op, got, want)
		}
		switch tc.op {
		case "if", "memory", "serve", "remember":
			if got := rejectRefrainImpureHead(line{42, tc.op + " recalled\tx"}); fmt.Sprint(got) != want {
				t.Errorf("raw %q got %v, want %s", tc.op, got, want)
			}
		}
	}
}

func TestRefrainExitPolicy(t *testing.T) {
	call := &expr{kind: exprCall, isSelfCall: true}
	for _, op := range []string{"return", "fail", "break", "expect", "bind"} {
		for bits := range 12 {
			guard, value, reason := bits/4, bits&2 != 0, bits&1 != 0
			ins := &instruction{op: op}
			if guard != 0 {
				ins.cond = &cond{}
			}
			if guard == 2 {
				ins.cond.left = call
			}
			if value {
				ins.expr = call
			}
			if reason {
				ins.reason = call
			}

			stop, brk := op == "return" || (op == "fail" && guard == 0), op == "break"
			base, falls := false, false
			switch op {
			case "return":
				base = !value
			case "fail":
				base, falls = !value && guard != 2, guard == 1
			case "break":
			default:
				falls = guard != 2 && !value && !reason
			}
			if got, b := mustTerminateIR([]*instruction{ins}); got != stop || b != brk {
				t.Errorf("%s bits=%d termination got %t %t, want %t %t", op, bits, got, b, stop, brk)
			}
			if got, f, b := hasBaseCaseIR([]*instruction{ins}); got != base || f != falls || b != brk {
				t.Errorf("%s bits=%d paths got %t %t %t, want %t %t %t", op, bits, got, f, b, base, falls, brk)
			}
		}
	}
}
