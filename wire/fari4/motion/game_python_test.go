package motion

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGamePythonRejects(t *testing.T) {
	for name, body := range map[string]string{
		"scene":        "fn step()\nreturn 1\nend\nscene\nnode div\nend\nend\n",
		"durable":      "durable mem[4]\nfn step()\nreturn mem(0)\nend\n",
		"py keyword":   "fn class()\nreturn 1\nend\n",
		"no functions": "state x = 1\n",
		"missing end":  "fn step()\nreturn 1\n",
	} {
		src := "fari 4\nexport game test\n" + body
		if name != "missing end" {
			src += "end\n"
		}
		if _, err := CompileGamePython([]byte(src)); err == nil {
			t.Errorf("%s: unexpectedly compiled", name)
		}
	}
}

func TestGamePythonDifferentialParityWithGo(t *testing.T) {
	src := []byte(`fari 4
export game sample
state cells[4]
state bias = 1.5
state n = 7
fn start()
  set cells(0) = 1
  set cells(1) = -7 % 3
end
fn add_cell(i, delta)
  let prev = cells(i)
  set cells(i) = prev + delta
  return cells(i)
end
fn keyword_params(class, def, self, return_val)
  return class + def + self + return_val
end
fn scale(float)
  return float * 2
end
fn math_check(x)
  let r = round(x)
  let c = clamp(x, -2, 2)
  let l = log(exp(c))
  return r * 10 + l
end
fn round_sign(x)
  return round(x)
end
fn edge_math(a, b)
  let m1 = min(a, b)
  let m2 = max(a, b)
  return hypot(m1, m2) + floor(a) + ceil(b) + sin(a) + cos(b) + atan2(a, b)
end
fn safe_pow(a, b)
  return pow(a, b)
end
fn pow_nan_edges(b)
  return pow(b / b, 0) + pow(1, b / b)
end
fn atan2_neg_zero(z)
  return atan2(0, -0)
end
fn atan2_var_neg_zero(z)
  return atan2(0, -z)
end
fn s_n()
  return n + 1
end
fn a_cells()
  return cells(0) + 2
end
fn ceil_neg(x)
  return ceil(x)
end
fn floor_neg_zero(z)
  return floor(-z)
end
fn pow_neg_inf_sign()
  return choose(pow(0-10, 1001) < 0, 1, 2)
end
fn pow_neg_zero_odd_sign(z)
  return choose(pow(-z, -1) < 0, 1, 2)
end
fn min_pow_neg_inf()
  return min(pow(0-10, 1001), 5)
end
fn min_neg_zero(z)
  return min(-z, 0)
end
fn min_pos_neg_zero(z)
  return min(0, -z)
end
fn max_pos_neg_zero(z)
  return max(0, -z)
end
fn div_check(a, b)
  return a / b
end
fn short_circuit(flag)
  let a = choose(flag, 42, cells(99))
  let b = 0 && (bias / 0)
  let c = 1 || cells(99)
  when flag
    return a + b + c
  else
    return -1
  end
end
fn empty_blocks(x)
  when x > 0
  else
  end
  repeat k 2
  end
  return x
end
fn sum_twice(limit)
  var acc = 0
  repeat i 4
    when i < limit
      set acc = acc + i
    end
  end
  repeat i 4
    set acc = acc + cells(i)
  end
  return acc + bias
end
fn blow_budget()
  repeat i 4096
    repeat j 4096
    end
  end
end
fn deep_add()
  return ` + strings.Repeat("1+", 250) + `1
end
fn deep_and()
  return ` + strings.Repeat("1&&", 250) + `1
end
fn deep_or()
  return ` + strings.Repeat("0||", 250) + `1
end
end
`)
	goProg, err := CompileGameGo(src, "sample")
	if err != nil {
		t.Fatalf("CompileGameGo failed: %v", err)
	}
	pyProg, err := CompileGamePython(src)
	if err != nil {
		t.Fatalf("CompileGamePython failed: %v", err)
	}
	pyProg2, err := CompileGamePython(src)
	if err != nil || !bytes.Equal(pyProg.Python, pyProg2.Python) {
		t.Fatalf("nondeterministic Python output: %v", err)
	}
	if !strings.Contains(string(pyProg.Python), "SOURCE_SHA256") || !strings.Contains(string(pyProg.Python), "class Machine:") {
		t.Fatalf("unexpected Python header:\n%s", pyProg.Python[:min(len(pyProg.Python), 300)])
	}

	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}

	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "sample")
	if err := os.MkdirAll(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/diffcheck\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_gen.go"), goProg.Go, 0600); err != nil {
		t.Fatal(err)
	}

	goRunner := `package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"example.org/diffcheck/sample"
)

type stepRes struct {
	Name   string  ` + "`json:\"name\"`" + `
	OK     bool    ` + "`json:\"ok\"`" + `
	Val    float64 ` + "`json:\"val,omitempty\"`" + `
	NegZero bool   ` + "`json:\"neg_zero,omitempty\"`" + `
	Err    string  ` + "`json:\"err,omitempty\"`" + `
}

func record(out *[]stepRes, name string, v float64, err error) {
	if err != nil {
		*out = append(*out, stepRes{Name: name, OK: false, Err: err.Error()})
		return
	}
	*out = append(*out, stepRes{Name: name, OK: true, Val: v, NegZero: v == 0 && math.Signbit(v)})
}

func main() {
	m, err := sample.New()
	if err != nil {
		panic(err)
	}
	var out []stepRes
	v, e := m.AddCell(0, 2); record(&out, "add_0_2", v, e)
	v, e = m.AddCell(1, 0); record(&out, "add_1_0", v, e)
	v, e = m.KeywordParams(1, 2, 3, 4); record(&out, "kw", v, e)
	v, e = m.Scale(2); record(&out, "scale_float_param", v, e)
	v, e = m.Scale(math.Copysign(0, -1)); record(&out, "scale_float_param_zero", v, e)
	v, e = m.Scale(math.NaN()); record(&out, "scale_float_param_nan", v, e)
	v, e = m.MathCheck(-1.5); record(&out, "math_-1.5", v, e)
	v, e = m.MathCheck(0.49999999999999994); record(&out, "math_0.5ulp", v, e)
	v, e = m.RoundSign(-0.25); record(&out, "round_negzero", v, e)
	v, e = m.RoundSign(-0.5); record(&out, "round_neg_half", v, e)
	v, e = m.RoundSign(2.5); record(&out, "round_2.5", v, e)
	v, e = m.EdgeMath(-1.25, 2.75); record(&out, "edge_math", v, e)
	v, e = m.SafePow(2, 10); record(&out, "pow_2_10", v, e)
	v, e = m.SafePow(0, 0); record(&out, "pow_0_0", v, e)
	v, e = m.SafePow(-2, 0.5); record(&out, "pow_neg_half", v, e)
	v, e = m.SafePow(10, 400); record(&out, "pow_overflow", v, e)
	v, e = m.PowNanEdges(0); record(&out, "pow_nan_edges", v, e)
	v, e = m.Atan2NegZero(0); record(&out, "atan2_neg_zero", v, e)
	v, e = m.Atan2VarNegZero(0); record(&out, "atan2_var_neg_zero", v, e)
	v, e = m.SN(); record(&out, "s_n_method", v, e)
	v, e = m.ACells(); record(&out, "a_cells_method", v, e)
	v, e = m.CeilNeg(-0.5); record(&out, "ceil_-0.5", v, e)
	v, e = m.FloorNegZero(0); record(&out, "floor_-z", v, e)
	v, e = m.PowNegInfSign(); record(&out, "pow_-10_1001_lt0", v, e)
	v, e = m.PowNegZeroOddSign(0); record(&out, "pow_-z_-1_lt0", v, e)
	v, e = m.MinPowNegInf(); record(&out, "min_pow_-10_1001", v, e)
	v, e = m.MinNegZero(0); record(&out, "min_-z_0", v, e)
	v, e = m.MinPosNegZero(0); record(&out, "min_0_-z", v, e)
	v, e = m.MaxPosNegZero(0); record(&out, "max_0_-z", v, e)
	v, e = m.DeepAdd(); record(&out, "deep_add", v, e)
	v, e = m.DeepAnd(); record(&out, "deep_and", v, e)
	v, e = m.DeepOr(); record(&out, "deep_or", v, e)
	v, e = m.DivCheck(7, 2); record(&out, "div_7_2", v, e)
	v, e = m.DivCheck(1, 0); record(&out, "div_1_0", v, e)
	v, e = m.ShortCircuit(1); record(&out, "sc_1", v, e)
	v, e = m.EmptyBlocks(9); record(&out, "empty_9", v, e)
	v, e = m.SumTwice(3); record(&out, "sum_3", v, e)
	v, e = m.AddCell(4, 1); record(&out, "oob_4", v, e)
	v, e = m.AddCell(1234567, 1); record(&out, "oob_1234567", v, e)
	v, e = m.AddCell(123456, 1); record(&out, "oob_123456", v, e)
	v, e = m.AddCell(0.00001, 1); record(&out, "oob_1e-5", v, e)
	v, e = m.AddCell(0.5, 1); record(&out, "frac_idx", v, e)
	v, e = m.AddCell(0, math.NaN()); record(&out, "nan_arg", v, e)
	v, e = m.AddCell(0, math.Inf(1)); record(&out, "inf_arg", v, e)
	v, e = m.BlowBudget(); record(&out, "budget", v, e)
	v, e = m.AddCell(0, 1); record(&out, "post_budget", v, e)
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(goRunner), 0600); err != nil {
		t.Fatal(err)
	}
	goCmd := exec.Command("go", "run", ".")
	goCmd.Dir = dir
	goCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	goOut, err := goCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go diff runner failed: %v\n%s", err, goOut)
	}

	pyFile := filepath.Join(dir, "sample_gen.py")
	if err := os.WriteFile(pyFile, pyProg.Python, 0600); err != nil {
		t.Fatal(err)
	}
	pyRunner := `import json, math, sys
sys.path.insert(0, sys.argv[1])
import sample_gen

m = sample_gen.new()
out = []
def rec(name, fn):
    try:
        v = fn()
        out.append({"name": name, "ok": True, "val": v, "neg_zero": v == 0.0 and math.copysign(1.0, v) < 0.0})
    except sample_gen.GameFault as e:
        out.append({"name": name, "ok": False, "err": str(e)})

rec("add_0_2", lambda: m.add_cell(0, 2))
rec("add_1_0", lambda: m.add_cell(1, 0))
rec("kw", lambda: m.keyword_params(1, 2, 3, 4))
rec("scale_float_param", lambda: m.scale(2.0))
rec("scale_float_param_zero", lambda: m.scale(float=-0.0))
rec("scale_float_param_nan", lambda: m.scale(math.nan))
rec("math_-1.5", lambda: m.math_check(-1.5))
rec("math_0.5ulp", lambda: m.math_check(0.49999999999999994))
rec("round_negzero", lambda: m.round_sign(-0.25))
rec("round_neg_half", lambda: m.round_sign(-0.5))
rec("round_2.5", lambda: m.round_sign(2.5))
rec("edge_math", lambda: m.edge_math(-1.25, 2.75))
rec("pow_2_10", lambda: m.safe_pow(2, 10))
rec("pow_0_0", lambda: m.safe_pow(0, 0))
rec("pow_neg_half", lambda: m.safe_pow(-2, 0.5))
rec("pow_overflow", lambda: m.safe_pow(10, 400))
rec("pow_nan_edges", lambda: m.pow_nan_edges(0))
rec("atan2_neg_zero", lambda: m.atan2_neg_zero(0))
rec("atan2_var_neg_zero", lambda: m.atan2_var_neg_zero(0))
rec("s_n_method", lambda: m.s_n())
rec("a_cells_method", lambda: m.a_cells())
rec("ceil_-0.5", lambda: m.ceil_neg(-0.5))
rec("floor_-z", lambda: m.floor_neg_zero(0))
rec("pow_-10_1001_lt0", lambda: m.pow_neg_inf_sign())
rec("pow_-z_-1_lt0", lambda: m.pow_neg_zero_odd_sign(0))
rec("min_pow_-10_1001", lambda: m.min_pow_neg_inf())
rec("min_-z_0", lambda: m.min_neg_zero(0))
rec("min_0_-z", lambda: m.min_pos_neg_zero(0))
rec("max_0_-z", lambda: m.max_pos_neg_zero(0))
rec("deep_add", lambda: m.deep_add())
rec("deep_and", lambda: m.deep_and())
rec("deep_or", lambda: m.deep_or())
rec("div_7_2", lambda: m.div_check(7, 2))
rec("div_1_0", lambda: m.div_check(1, 0))
rec("sc_1", lambda: m.short_circuit(1))
rec("empty_9", lambda: m.empty_blocks(9))
rec("sum_3", lambda: m.sum_twice(3))
rec("oob_4", lambda: m.add_cell(4, 1))
rec("oob_1234567", lambda: m.add_cell(1234567, 1))
rec("oob_123456", lambda: m.add_cell(123456, 1))
rec("oob_1e-5", lambda: m.add_cell(0.00001, 1))
rec("frac_idx", lambda: m.add_cell(0.5, 1))
rec("nan_arg", lambda: m.add_cell(0, math.nan))
rec("inf_arg", lambda: m.add_cell(0, math.inf))
rec("budget", lambda: m.blow_budget())
rec("post_budget", lambda: m.add_cell(0, 1))
print(json.dumps(out))
`
	pyOut, err := exec.Command(pyBin, "-c", pyRunner, dir).CombinedOutput()
	if err != nil {
		t.Fatalf("python3 diff runner failed: %v\n%s", err, pyOut)
	}

	type stepRes struct {
		Name    string  `json:"name"`
		OK      bool    `json:"ok"`
		Val     float64 `json:"val"`
		NegZero bool    `json:"neg_zero"`
		Err     string  `json:"err"`
	}
	var goRes, pyRes []stepRes
	if err := json.Unmarshal(goOut, &goRes); err != nil {
		t.Fatalf("parse Go diff output: %v\n%s", err, goOut)
	}
	if err := json.Unmarshal(pyOut, &pyRes); err != nil {
		t.Fatalf("parse Python diff output: %v\n%s", err, pyOut)
	}
	if len(goRes) != len(pyRes) {
		t.Fatalf("result count mismatch: Go=%d Py=%d", len(goRes), len(pyRes))
	}
	for i := range goRes {
		g, p := goRes[i], pyRes[i]
		if g.Name != p.Name || g.OK != p.OK {
			t.Fatalf("step %d divergence: Go=%+v Py=%+v", i, g, p)
		}
		if g.OK {
			if g.NegZero != p.NegZero {
				t.Errorf("%s neg-zero sign mismatch: Go=%v Py=%v", g.Name, g.NegZero, p.NegZero)
			}
			if math.Abs(g.Val-p.Val) > 1e-12 {
				t.Errorf("%s value mismatch: Go=%.17g Py=%.17g", g.Name, g.Val, p.Val)
			}
		} else if g.Err != p.Err {
			t.Errorf("%s error mismatch: Go=%q Py=%q", g.Name, g.Err, p.Err)
		}
	}
}
