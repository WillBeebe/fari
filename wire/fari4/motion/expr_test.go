package motion

import (
	"os/exec"
	"strings"
	"testing"
)

func TestExprRejectsUnsupported(t *testing.T) {
	bad := []string{"", "pi", "x.y", "x[0]", `\"x\"`, "1 // hi", "1 /* hi */", "0x10", "0b10", "1_000", "1e9999", "NaN", "Infinity", "x & 1", "x ? 1 : 2", "sin()", "sin(1,2)", "min(1)", "choose(1,2)", "clamp(1,2,3,4)", "unknown(1)", "x = 1", "1;2", "1,2", "sin(1,)", strings.Repeat("(", 129) + "1" + strings.Repeat(")", 129), strings.Repeat("1+", 1024) + "1", strings.Repeat(" ", maxExprSource+1)}
	for _, source := range bad {
		if got, err := expr(source, map[string]string{"x": "_x"}); err == nil {
			t.Errorf("expr(%q) unexpectedly emitted %q", source, got)
		}
	}
}

func TestExprJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is unavailable")
	}
	cases := []struct{ source, want string }{
		{"1+2*3", "7"}, {"(1+2)*3", "9"}, {"010+0.5+.25+1e1", "20.75"},
		{"x > 2 && x != 4", "1"}, {"!x || x == 3", "1"}, {"1 < 2 < 2", "1"},
		{"choose(x-3, 7, 9)", "9"}, {"clamp(x, 4, 8)", "4"},
		{"min(5, max(1, pow(2, 2)))", "4"}, {"atan2(0,1)+hypot(3,4)", "5"},
		{"floor(1.9)+ceil(.1)+round(1.5)+abs(-2)+sqrt(4)+sin(0)+cos(0)+exp(0)", "10"},
	}
	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			js, err := expr(tc.source, map[string]string{"x": "_x"})
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(node, "-e", "const _x=3; process.stdout.write(String("+js+"))").CombinedOutput()
			if err != nil || string(out) != tc.want {
				t.Errorf("emitted %s; got %q (%v), want %s", js, out, err, tc.want)
			}
		})
	}
}

func TestExprDoesNotDuplicateOperands(t *testing.T) {
	for _, source := range []string{"clamp(x,x,x)", "choose(x,x,x)", "x && x", "x || x"} {
		js, err := expr(source, map[string]string{"x": "_value"})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.Count(js, "_value"), strings.Count(source, "x"); got != want {
			t.Errorf("%s: got %s", source, js)
		}
	}
}

func TestExprShortCircuits(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is unavailable")
	}
	for _, source := range []string{"choose(1, 42, boom)", "choose(0, boom, 42)", "0 && boom", "1 || boom"} {
		js, err := expr(source, map[string]string{"boom": "boom"})
		if err != nil {
			t.Fatal(err)
		}
		program := "Object.defineProperty(globalThis,'boom',{get(){throw Error('evaluated')}}); void (" + js + ");"
		if out, err := exec.Command(node, "-e", program).CombinedOutput(); err != nil {
			t.Errorf("%s: %s (%v)", source, out, err)
		}
	}
}
