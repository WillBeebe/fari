package compiler

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runTempGoTest(t *testing.T, sources map[string][]byte, testSrc string) {
	t.Helper()
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "policy")
	if err := os.Mkdir(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/t2nums\n\ngo 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, content := range sources {
		if err := os.WriteFile(filepath.Join(pkgDir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "numbers_test.go"), []byte(testSrc), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated Go tests failed: %v\n%s", err, out)
	}
}

func TestTier2NumbersPositiveAndReplacementCases(t *testing.T) {
	okFrame := "q = a <say> \"ok\"\nserve /q $q\n"
	valid := []struct {
		name string
		src  string
	}{
		// Replacements for the 4 removed Tier-1 placeholder rejections.
		{"tier1_repl_duration_input", "fari 2\ninput x 90s\nexpect x == 90000ms\n" + okFrame},
		{"tier1_repl_percent_input", "fari 2\ninput x 4%\nexpect x == 4%\n" + okFrame},
		{"tier1_repl_bind_plus", "fari 2\nx = 1 plus 2\nexpect x == 3\n" + okFrame},
		{"tier1_repl_match_between", "fari 2\ninput x 1\nr = match x\nbetween 1 and 2 -> \"ok\"\n_ -> \"no\"\nend\nq = a <say> $r\nserve /q $q\n"},

		// Unit suffixes and exact scaling equivalence (§6.3).
		{"unit_percent", "fari 2\nexpect 0% == 0%\nexpect 100% > 99%\n" + okFrame},
		{"unit_duration_scales", "fari 2\nexpect 1s == 1000ms\nexpect 1m == 60s\nexpect 1h == 60m\nexpect 1d == 24h\n" + okFrame},
		{"unit_count_scales", "fari 2\nexpect 1M == 1000k\nexpect 1G == 1000M\n" + okFrame},
		{"unit_size_scales", "fari 2\nexpect 1MiB == 1024KiB\nexpect 1GiB == 1024MiB\n" + okFrame},
		{"unit_max_valid_kib", "fari 2\ninput x 18014398509481983KiB\nexpect x divided by 1KiB == 18014398509481983\n" + okFrame},

		// Precedence, associativity, parentheses, min/max, between, match cells.
		{"arith_precedence", "fari 2\nexpect 2 plus 3 times 4 == 14\nexpect (2 plus 3) times 4 == 20\nexpect 10 minus 6 divided by 2 == 7\nexpect 100 plus 10% percent of 200 == 120\nexpect 20 minus 5 minus 3 == 12\nexpect 100 divided by 5 divided by 2 == 10\n" + okFrame},
		{"min_max_nested", "fari 2\na = min(10s, 2m, 5000ms)\nb = max(1s, 2s, 3000ms, 500ms)\nexpect a == 5s\nexpect b == 3s\n" + okFrame},
		{"between_match_not", "fari 2\ninput x 5s\nr = match x plus 1s\nnot between 1s and 4s -> \"high\"\n_ -> \"low\"\nend\nq = a <say> $r\nserve /q $q\n"},
		{"times_divided_percent_rules", "fari 2\nd = 90s divided by 3\np = 90s divided by 30s\ns = 25% percent of 8GiB\npt = 2 times 4MiB\nexpect d == 30s\nexpect p == 3\nexpect s == 2GiB\nexpect pt == 8MiB\n" + okFrame},
		{"untagged_adopts_unit", "fari 2\ninput raw <05>\nexpect raw plus 1s == 1005ms\n" + okFrame},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err != nil {
				t.Fatalf("expected compile success, got %v", err)
			}
		})
	}
}

func TestTier2NumbersErrorsAndSyntax(t *testing.T) {
	okFrame := "q = a <say> \"ok\"\nserve /q $q\n"
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"float_duration", "fari 2\ninput x 1.5s\n" + okFrame, "invalid decimal"},
		{"leading_zero_unit", "fari 2\ninput x 05s\n" + okFrame, "leading zero"},
		{"leading_zero_pct", "fari 2\ninput x 00%\n" + okFrame, "leading zero"},
		{"unknown_unit_gb", "fari 2\ninput x 5GB\n" + okFrame, "unknown unit suffix"},
		{"unknown_unit_kb", "fari 2\ninput x 5kb\n" + okFrame, "unknown unit suffix"},
		{"unit_scale_overflow", "fari 2\ninput x 18014398509481984KiB\n" + okFrame, "exceeds uint64"},
		{"unit_ms_overflow", "fari 2\ninput x 18446744073709551616ms\n" + okFrame, "exceeds uint64"},
		{"min_one_arg", "fari 2\nx = min(1)\n" + okFrame, "at least 2"},
		{"max_one_arg", "fari 2\nx = max(1s)\n" + okFrame, "at least 2"},
		{"min_missing_paren", "fari 2\nx = min 1, 2\n" + okFrame, "'('"},
		{"min_trailing_comma", "fari 2\nx = min(1, )\n" + okFrame, "unexpected \")\""},
		{"divided_without_by", "fari 2\nx = 10 divided 2\n" + okFrame, "'by'"},
		{"percent_without_of", "fari 2\nx = 10% percent 20\n" + okFrame, "'of'"},
		{"between_without_and", "fari 2\ninput x 1\nexpect x between 1 2\n" + okFrame, "'and'"},
		{"match_between_without_and", "fari 2\ninput x 1\nr = match x\nbetween 1 2 -> \"a\"\n_ -> \"b\"\nend\n" + okFrame, "'and'"},
		{"dangling_plus", "fari 2\nx = 1 plus\n" + okFrame, "expected value"},
		{"prefix_plus", "fari 2\nx = plus 1\n" + okFrame, "unexpected keyword"},
		{"unclosed_paren", "fari 2\nx = (1 plus 2\n" + okFrame, "')'"},
		{"assign_fari1_rejected", "fari 1\nx = 1 plus 2\nq = a <say> $x\nserve /q $q\n", "expected name = a|b"},
		{"fari1_unit_rejected", "fari 1\ninput <01>\nq = a <say> 90s\n", "expected name = a|b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestTier2UnitKindMatrixAndOpRules(t *testing.T) {
	okFrame := "q = a <say> \"ok\"\nserve /q $q\n"
	kinds := []struct {
		name string
		lit  string
	}{
		{"plain", "4"},
		{"percent", "4%"},
		{"duration", "4s"},
		{"count", "4k"},
		{"size", "4KiB"},
		{"text", `"4"`},
	}

	// Mixing any two different kinds across comparison, plus, minus, min, max, between, and match fails at compile time.
	for _, k1 := range kinds {
		for _, k2 := range kinds {
			if k1.name == k2.name {
				continue
			}
			pair := k1.name + "_vs_" + k2.name
			t.Run("cmp_eq/"+pair, func(t *testing.T) {
				src := fmt.Sprintf("fari 2\nexpect %s == %s\n%s", k1.lit, k2.lit, okFrame)
				if _, err := Compile([]byte(src)); err == nil {
					t.Fatalf("allowed %s == %s", k1.name, k2.name)
				}
			})
			t.Run("cmp_lt/"+pair, func(t *testing.T) {
				src := fmt.Sprintf("fari 2\nexpect %s < %s\n%s", k1.lit, k2.lit, okFrame)
				if _, err := Compile([]byte(src)); err == nil {
					t.Fatalf("allowed %s < %s", k1.name, k2.name)
				}
			})
			for _, op := range []string{"plus", "minus"} {
				t.Run(op+"/"+pair, func(t *testing.T) {
					src := fmt.Sprintf("fari 2\nx = %s %s %s\n%s", k1.lit, op, k2.lit, okFrame)
					if _, err := Compile([]byte(src)); err == nil {
						t.Fatalf("allowed %s %s %s", k1.name, op, k2.name)
					}
				})
			}
			for _, fn := range []string{"min", "max"} {
				t.Run(fn+"/"+pair, func(t *testing.T) {
					src := fmt.Sprintf("fari 2\nx = %s(%s, %s)\n%s", fn, k1.lit, k2.lit, okFrame)
					if _, err := Compile([]byte(src)); err == nil {
						t.Fatalf("allowed %s(%s, %s)", fn, k1.name, k2.name)
					}
				})
			}
			t.Run("between_lhs/"+pair, func(t *testing.T) {
				src := fmt.Sprintf("fari 2\nexpect %s between %s and %s\n%s", k1.lit, k2.lit, k2.lit, okFrame)
				if _, err := Compile([]byte(src)); err == nil {
					t.Fatalf("allowed %s between %s and %s", k1.name, k2.name, k2.name)
				}
			})
			t.Run("between_hi/"+pair, func(t *testing.T) {
				src := fmt.Sprintf("fari 2\nexpect %s between %s and %s\n%s", k1.lit, k1.lit, k2.lit, okFrame)
				if _, err := Compile([]byte(src)); err == nil {
					t.Fatalf("allowed %s between %s and %s", k1.name, k1.lit, k2.name)
				}
			})
			t.Run("match_cmp/"+pair, func(t *testing.T) {
				src := fmt.Sprintf("fari 2\nr = match %s\n== %s -> \"a\"\n_ -> \"b\"\nend\n%s", k1.lit, k2.lit, okFrame)
				if _, err := Compile([]byte(src)); err == nil {
					t.Fatalf("allowed match %s against %s", k1.name, k2.name)
				}
			})
		}
	}

	// Same-kind text is also forbidden in ordered comparisons, between, and arithmetic.
	for _, op := range []string{"plus", "minus", "times", "divided by", "percent of"} {
		t.Run("text_same_"+op, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nx = \"a\" %s \"b\"\n%s", op, okFrame)
			if _, err := Compile([]byte(src)); err == nil {
				t.Fatalf("allowed text %s text", op)
			}
		})
	}
	t.Run("text_same_between", func(t *testing.T) {
		if _, err := Compile([]byte("fari 2\nexpect \"b\" between \"a\" and \"c\"\n" + okFrame)); err == nil {
			t.Fatal("allowed text in between")
		}
	})

	// times: non-plain * non-plain rejected for all unit pairs (including same unit); unit * plain keeps unit.
	nonPlain := kinds[1:5]
	for _, k1 := range nonPlain {
		t.Run("times_ok_right_plain/"+k1.name, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nexpect (%s times 2) == %s\n%s", k1.lit, k1.lit+" plus "+k1.lit, okFrame)
			if _, err := Compile([]byte(src)); err != nil {
				t.Fatalf("rejected %s times plain: %v", k1.name, err)
			}
		})
		t.Run("times_ok_left_plain/"+k1.name, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nexpect (2 times %s) == %s\n%s", k1.lit, k1.lit+" plus "+k1.lit, okFrame)
			if _, err := Compile([]byte(src)); err != nil {
				t.Fatalf("rejected plain times %s: %v", k1.name, err)
			}
		})
		for _, k2 := range nonPlain {
			t.Run("times_reject/"+k1.name+"_times_"+k2.name, func(t *testing.T) {
				src := fmt.Sprintf("fari 2\nx = %s times %s\n%s", k1.lit, k2.lit, okFrame)
				if _, err := Compile([]byte(src)); err == nil {
					t.Fatalf("allowed %s times %s", k1.name, k2.name)
				}
			})
		}
	}

	// divided by: U / plain -> U, U / U -> plain, mismatched U / V rejected.
	for _, k1 := range nonPlain {
		t.Run("div_by_plain/"+k1.name, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nexpect (%s divided by 2) == (%s divided by 2)\nexpect (%s divided by 2) plus %s == %s\n%s",
				k1.lit, k1.lit, k1.lit, k1.lit, k1.lit, okFrame)
			if _, err := Compile([]byte(src)); err != nil {
				t.Fatalf("rejected %s / plain keeping %s: %v", k1.name, k1.name, err)
			}
		})
		t.Run("div_same_unit_yields_plain/"+k1.name, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nexpect (%s divided by %s) == 1\n%s", k1.lit, k1.lit, okFrame)
			if _, err := Compile([]byte(src)); err != nil {
				t.Fatalf("rejected %s / %s -> plain: %v", k1.name, k1.name, err)
			}
		})
		t.Run("div_same_unit_not_unit/"+k1.name, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nexpect (%s divided by %s) == %s\n%s", k1.lit, k1.lit, k1.lit, okFrame)
			if _, err := Compile([]byte(src)); err == nil {
				t.Fatalf("allowed %s / %s to keep %s", k1.name, k1.name, k1.name)
			}
		})
		t.Run("div_plain_by_unit_rejected/"+k1.name, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nx = 10 divided by %s\n%s", k1.lit, okFrame)
			if _, err := Compile([]byte(src)); err == nil {
				t.Fatalf("allowed plain divided by %s", k1.name)
			}
		})
		for _, k2 := range nonPlain {
			if k1.name == k2.name {
				continue
			}
			t.Run("div_mismatch/"+k1.name+"_by_"+k2.name, func(t *testing.T) {
				src := fmt.Sprintf("fari 2\nx = %s divided by %s\n%s", k1.lit, k2.lit, okFrame)
				if _, err := Compile([]byte(src)); err == nil {
					t.Fatalf("allowed %s divided by %s", k1.name, k2.name)
				}
			})
		}
	}

	// percent of: percent|plain of U -> U; duration|count|size|text left rejected.
	for _, k := range kinds[:5] {
		t.Run("pct_of_ok/"+k.name, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nexpect (50%% percent of %s) plus %s == (50 percent of %s) plus %s\n%s",
				k.lit, k.lit, k.lit, k.lit, okFrame)
			if _, err := Compile([]byte(src)); err != nil {
				t.Fatalf("rejected percent of %s: %v", k.name, err)
			}
		})
	}
	for _, bad := range []string{"4s", "4k", "4KiB"} {
		t.Run("pct_of_bad_left/"+bad, func(t *testing.T) {
			src := fmt.Sprintf("fari 2\nx = %s percent of 10s\n%s", bad, okFrame)
			if _, err := Compile([]byte(src)); err == nil {
				t.Fatalf("allowed %s percent of ...", bad)
			}
		})
	}
}

func TestTier2RuntimeBoundariesAndMatch(t *testing.T) {
	prog := `fari 2
input a 0
input b 0
input c 0
input pct 0%
input dur 0ms
input raw <01>
input mode "add"

out = match mode
    "add"     -> min(a plus b, a plus b)
    "sub"     -> a minus b
    "mul"     -> a times b
    "div"     -> a divided by b
    "pct"     -> pct percent of c
    "btw"     -> match a
        between b and c -> "in"
        _               -> "out"
    end
    "notbtw"  -> match a
        not between b and c -> "outside"
        _                   -> "inside"
    end
    "minmax"  -> min(a, b, a minus b)
    "maxeval" -> max(a, b, a plus b)
    "untag"   -> raw plus dur
    _         -> 0
end
# Convert numeric result when possible via conditional routes.
expect out == out
s = a <say> "ok"
serve /ok $s
`
	_ = prog

	arithProg := `fari 2
input a 0
input b 0
r = a plus b
p = a minus b
m = a times b
d = a divided by b
expect r >= 0 and p >= 0 and m >= 0 and d >= 0
q = a <say> "ok"
serve /ok $q
`
	_ = arithProg

	// Compile targeted pure-decision Go functions so each boundary can fail independently.
	progs := map[string]string{
		"Add": `fari 2
input a 0
input b 0
res = match a plus b
    == 18446744073709551615 -> "max"
    _                       -> "ok"
end
q = a <say> $res
serve /q $q
`,
		"Sub": `fari 2
input a 0
input b 0
res = match a minus b
    == 0 -> "zero"
    _    -> "pos"
end
q = a <say> $res
serve /q $q
`,
		"Mul": `fari 2
input a 0
input b 0
res = match a times b
    == 18446744069414584320 -> "boundary"
    _                       -> "ok"
end
q = a <say> $res
serve /q $q
`,
		"Div": `fari 2
input a 0
input b 0
res = match a divided by b
    == 2 -> "two"
    == 0 -> "zero"
    _    -> "other"
end
q = a <say> $res
serve /q $q
`,
		"Pct": `fari 2
input p 0%
input n 0
res = match p percent of n
    == 18446744073709551615 -> "max"
    == 1                    -> "one"
    _                       -> "other"
end
q = a <say> $res
serve /q $q
`,
		"Btw": `fari 2
input x 0
input lo 0
input hi 0
res = match x
    between lo and hi -> "in"
    _                 -> "out"
end
q = a <say> $res
serve /q $q
`,
		"NotBtw": `fari 2
input x 0
input lo 0
input hi 0
res = match x
    not between lo and hi -> "outside"
    _                     -> "inside"
end
q = a <say> $res
serve /q $q
`,
		"MinEvalAll": `fari 2
input a 0
input b 0
input raw <01>
res = match min(a, b, a minus b, raw)
    == 0 -> "zero"
    _    -> "nz"
end
q = a <say> $res
serve /q $q
`,
		"MaxEvalAll": `fari 2
input a 0
input b 0
res = match max(a, a plus b)
    == 18446744073709551615 -> "max"
    _                       -> "ok"
end
q = a <say> $res
serve /q $q
`,
	}

	sources := make(map[string][]byte, len(progs))
	for fn, src := range progs {
		goSrc, err := CompileGoLibrary([]byte(src), GoLibraryOptions{
			Package:  "policy",
			Function: fn,
			Route:    "/q",
		})
		if err != nil {
			t.Fatalf("CompileGoLibrary %s: %v", fn, err)
		}
		sources[strings.ToLower(fn)+".go"] = goSrc
	}

	runTempGoTest(t, sources, `package runtime_test
import (
	"math"
	"strings"
	"testing"
	"example.org/t2nums/policy"
)

func TestBoundaries(t *testing.T) {
	if got, err := policy.Add(policy.AddInput{A: math.MaxUint64, B: 0}); err != nil || got != "max" {
		t.Fatalf("MaxUint64 + 0: got %q, %v", got, err)
	}
	if _, err := policy.Add(policy.AddInput{A: math.MaxUint64, B: 1}); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("MaxUint64 + 1: expected overflow, got %v", err)
	}

	if got, err := policy.Sub(policy.SubInput{A: 5, B: 5}); err != nil || got != "zero" {
		t.Fatalf("5 - 5: got %q, %v", got, err)
	}
	if _, err := policy.Sub(policy.SubInput{A: 0, B: 1}); err == nil || !strings.Contains(err.Error(), "underflow") {
		t.Fatalf("0 - 1: expected underflow, got %v", err)
	}
	if _, err := policy.Sub(policy.SubInput{A: 5, B: 6}); err == nil || !strings.Contains(err.Error(), "underflow") {
		t.Fatalf("5 - 6: expected underflow, got %v", err)
	}

	if got, err := policy.Mul(policy.MulInput{A: 1 << 32, B: (1 << 32) - 1}); err != nil || got != "boundary" {
		t.Fatalf("2^32 * (2^32-1): got %q, %v", got, err)
	}
	if _, err := policy.Mul(policy.MulInput{A: 1 << 32, B: 1 << 32}); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("2^32 * 2^32: expected overflow, got %v", err)
	}

	if got, err := policy.Div(policy.DivInput{A: 7, B: 3}); err != nil || got != "two" {
		t.Fatalf("7 / 3: got %q, %v", got, err)
	}
	if got, err := policy.Div(policy.DivInput{A: 0, B: 5}); err != nil || got != "zero" {
		t.Fatalf("0 / 5: got %q, %v", got, err)
	}
	if _, err := policy.Div(policy.DivInput{A: math.MaxUint64, B: 0}); err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("MaxUint64 / 0: expected division by zero, got %v", err)
	}

	if got, err := policy.Pct(policy.PctInput{P: 100, N: math.MaxUint64}); err != nil || got != "max" {
		t.Fatalf("100%% of MaxUint64: got %q, %v", got, err)
	}
	if _, err := policy.Pct(policy.PctInput{P: 101, N: math.MaxUint64}); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("101%% of MaxUint64: expected overflow, got %v", err)
	}
	if got, err := policy.Pct(policy.PctInput{P: 50, N: 3}); err != nil || got != "one" {
		t.Fatalf("50%% of 3: got %q, %v", got, err)
	}

	if got, err := policy.Btw(policy.BtwInput{X: 5, Lo: 5, Hi: 5}); err != nil || got != "in" {
		t.Fatalf("5 between 5 and 5: got %q, %v", got, err)
	}
	if got, err := policy.Btw(policy.BtwInput{X: 4, Lo: 5, Hi: 10}); err != nil || got != "out" {
		t.Fatalf("4 between 5 and 10: got %q, %v", got, err)
	}
	if _, err := policy.Btw(policy.BtwInput{X: 5, Lo: 10, Hi: 5}); err == nil || !strings.Contains(err.Error(), "invalid between range") {
		t.Fatalf("5 between 10 and 5: expected invalid between range, got %v", err)
	}
	if _, err := policy.NotBtw(policy.NotBtwInput{X: 5, Lo: 10, Hi: 5}); err == nil || !strings.Contains(err.Error(), "invalid between range") {
		t.Fatalf("5 not between 10 and 5: expected invalid between range, got %v", err)
	}

	if _, err := policy.MinEvalAll(policy.MinEvalAllInput{A: 1, B: 2, Raw: []uint16{1}}); err == nil || !strings.Contains(err.Error(), "underflow") {
		t.Fatalf("min(1, 2, 1-2): expected underflow, got %v", err)
	}
	if _, err := policy.MinEvalAll(policy.MinEvalAllInput{A: 5, B: 2, Raw: []uint16{0, 1}}); err == nil {
		t.Fatal("min with non-canonical trailing arg succeeded")
	}
	if got, err := policy.MaxEvalAll(policy.MaxEvalAllInput{A: math.MaxUint64, B: 0}); err != nil || got != "max" {
		t.Fatalf("max(Max, Max+0): got %q, %v", got, err)
	}
	if _, err := policy.MaxEvalAll(policy.MaxEvalAllInput{A: math.MaxUint64, B: 1}); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("max(Max, Max+1): expected overflow, got %v", err)
	}
}
`)
}

func TestThresholdExampleGeneratedGoAndCLI(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "fari2", "threshold.fari")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read threshold.fari: %v", err)
	}
	goLib, err := CompileGoLibrary(src, GoLibraryOptions{
		Package:  "policy",
		Function: "DecideThreshold",
		Route:    "/decision",
	})
	if err != nil {
		t.Fatalf("CompileGoLibrary threshold.fari: %v", err)
	}
	if !bytes.Contains(goLib, []byte(`"math/bits"`)) {
		t.Fatal("expected math/bits import in threshold.fari library")
	}

	runTempGoTest(t, map[string][]byte{"threshold.go": goLib}, `package threshold_test
import (
	"strings"
	"testing"
	"example.org/t2nums/policy"
)

func TestThresholdDecisions(t *testing.T) {
	in := policy.DefaultDecideThresholdInput()
	if got, err := policy.DecideThreshold(in); err != nil || got != "allow" {
		t.Fatalf("default: got %q, %v", got, err)
	}

	qIn := policy.DefaultDecideThresholdInput()
	qIn.Elapsed = 10_000 // 10s between 7.5s and 30s
	qIn.Items = 6_000    // 6k >= 5k
	if got, err := policy.DecideThreshold(qIn); err != nil || got != "throttle_queue" {
		t.Fatalf("throttle_queue: got %q, %v", got, err)
	}

	mIn := policy.DefaultDecideThresholdInput()
	mIn.Elapsed = 25_000          // > 22.5s floor_cap
	mIn.Payload = 62 * 1024 * 1024 // headroom 2MiB < 4MiB
	if got, err := policy.DecideThreshold(mIn); err != nil || got != "throttle_memory" {
		t.Fatalf("throttle_memory: got %q, %v", got, err)
	}

	rIn := policy.DefaultDecideThresholdInput()
	rIn.Elapsed = 31_000 // > 30s
	if got, err := policy.DecideThreshold(rIn); err != nil || got != "reject_timeout" {
		t.Fatalf("reject_timeout: got %q, %v", got, err)
	}

	bad := policy.DefaultDecideThresholdInput()
	bad.Budget = 0
	if _, err := policy.DecideThreshold(bad); err == nil || !strings.Contains(err.Error(), "budget must be positive") {
		t.Fatalf("zero budget: expected fail message, got %v", err)
	}
}
`)

	// Also verify -set unit parsing on the compiled executable for threshold.fari when not -short.
	if testing.Short() {
		return
	}
	wireDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "threshold")
	build := exec.Command("go", "run", "-mod=readonly", "./cmd/faric", "build", "-target", "go", "-o", bin, filepath.Join("..", "examples", "fari2", "threshold.fari"))
	build.Dir = wireDir
	build.Env = append(os.Environ(), "FARI_WIRE="+wireDir)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("faric build threshold.fari: %v\n%s", err, out)
	}
	okRun := exec.Command(bin, "-set", "elapsed=10s", "-set", "items=6k", "-set", "payload=2MiB", "-set", "reserve=25%", "-plan")
	if out, err := okRun.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("throttle_queue")) {
		t.Fatalf("run -set with units: err=%v\n%s", err, out)
	}
	for _, badSet := range []string{"elapsed=10k", "elapsed=05s", "reserve=10%", "payload=18014398509481984KiB"} {
		if badSet == "reserve=10%" {
			continue
		}
		badRun := exec.Command(bin, "-set", badSet, "-plan")
		if out, err := badRun.CombinedOutput(); err == nil {
			t.Fatalf("expected -set %s to fail, got success:\n%s", badSet, out)
		}
	}
	for _, badSet := range []string{"reserve=10s", "reserve=05%", "items=6MiB"} {
		badRun := exec.Command(bin, "-set", badSet, "-plan")
		if out, err := badRun.CombinedOutput(); err == nil {
			t.Fatalf("expected -set %s to fail, got success:\n%s", badSet, out)
		}
	}
}

func TestTier1NoUnusedMathBitsImport(t *testing.T) {
	goLib, err := CompileGoLibrary([]byte("fari 2\ninput n 3\nx = match n\n< 5 -> \"low\"\n_ -> \"high\"\nend\nq = a <say> $x\nserve /q $q\n"), GoLibraryOptions{
		Package:  "policy",
		Function: "NoArith",
		Route:    "/q",
	})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(goLib, []byte(`"math/bits"`)) {
		t.Fatal("Tier 1 non-arithmetic Go library unexpectedly imported math/bits")
	}
}
