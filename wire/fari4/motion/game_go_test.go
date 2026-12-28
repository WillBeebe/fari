package motion

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGameGoRejects(t *testing.T) {
	const valid = "fari 4\nexport game test\nfn step()\nreturn 1\nend\nend\n"
	for _, pkg := range []string{"", "main", "_", "1bad", "func", "bad-pkg"} {
		if _, err := CompileGameGo([]byte(valid), pkg); err == nil {
			t.Errorf("accepted invalid package %q", pkg)
		}
	}
	for name, body := range map[string]string{
		"scene":           "fn step()\nreturn 1\nend\nscene\nnode div\nend\nend\n",
		"durable":         "durable mem[4]\nfn step()\nreturn mem(0)\nend\n",
		"method conflict": "fn foo_bar()\nreturn 1\nend\nfn fooBar()\nreturn 2\nend\n",
		"no functions":    "state x = 1\n",
	} {
		if _, err := CompileGameGo([]byte("fari 4\nexport game test\n"+body+"end\n"), "sample"); err == nil {
			t.Errorf("%s: unexpectedly compiled", name)
		}
	}
}

func TestGameGoCompileAndRun(t *testing.T) {
	src := []byte(`fari 4
export game sample
state cells[4]
state bias = 1.5
fn start()
  set cells(0) = 1
  set cells(1) = -7 % 3
end
fn add_cell(i, delta)
  let prev = cells(i)
  set cells(i) = prev + delta
  return cells(i)
end
fn keyword_params(type, range, m, res, err)
  return type + range + m + res + err
end
fn math_check(x)
  let r = round(x)
  let c = clamp(x, -2, 2)
  let l = log(exp(c))
  return r * 10 + l
end
fn short_circuit(flag)
  let a = choose(flag, 42, cells(99))
  let b = 0 && cells(99)
  let c = 1 || cells(99)
  when flag
    return a + b + c
  else
    return -1
  end
end
fn sum_twice(n)
  var acc = 0
  repeat i 4
    when i < n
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
end
`)
	p, err := CompileGameGo(src, "sample")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := CompileGameGo(src, "sample")
	if err != nil || !bytes.Equal(p.Go, p2.Go) {
		t.Fatal("nondeterministic Go output", err)
	}
	if !strings.Contains(string(p.Go), "package sample") || !strings.Contains(string(p.Go), "SourceSHA256") {
		t.Fatalf("unexpected generated header:\n%s", p.Go[:min(len(p.Go), 300)])
	}

	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "sample")
	if err := os.MkdirAll(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/gamecheck\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_gen.go"), p.Go, 0600); err != nil {
		t.Fatal(err)
	}
	testSrc := `package sample_test

import (
	"math"
	"strings"
	"testing"

	"example.org/gamecheck/sample"
)

func TestGeneratedGame(t *testing.T) {
	m, err := sample.New()
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.AddCell(0, 2)
	if err != nil || got != 3 {
		t.Fatalf("AddCell(0,2) = %v, %v; want 3", got, err)
	}
	// cells(1) was initialized to -7 % 3 = -1.
	got, err = m.AddCell(1, 0)
	if err != nil || got != -1 {
		t.Fatalf("AddCell(1,0) = %v, %v; want -1", got, err)
	}
	got, err = m.KeywordParams(1, 2, 3, 4, 5)
	if err != nil || got != 15 {
		t.Fatalf("KeywordParams = %v, %v; want 15", got, err)
	}
	// JS Math.round(-1.5) == -1; log(exp(-1.5)) == -1.5; -1*10 + -1.5 == -11.5.
	got, err = m.MathCheck(-1.5)
	if err != nil || math.Abs(got-(-11.5)) > 1e-12 {
		t.Fatalf("MathCheck(-1.5) = %v, %v; want -11.5", got, err)
	}
	// JS Math.round(0.49999999999999994) == 0.
	got, err = m.MathCheck(0.49999999999999994)
	if err != nil || math.Abs(got-0.49999999999999994) > 1e-12 {
		t.Fatalf("MathCheck(0.5-ulp) = %v, %v", got, err)
	}
	got, err = m.ShortCircuit(1)
	if err != nil || got != 43 {
		t.Fatalf("ShortCircuit(1) = %v, %v; want 43", got, err)
	}
	got, err = m.SumTwice(3)
	// i<3 -> 0+1+2=3; cells sum = 3 + (-1) + 0 + 0 = 2; bias = 1.5 -> 6.5.
	if err != nil || got != 6.5 {
		t.Fatalf("SumTwice(3) = %v, %v; want 6.5", got, err)
	}
	if _, err := m.AddCell(4, 1); err == nil {
		t.Fatal("accepted out-of-bounds index")
	}
	if _, err := m.AddCell(0.5, 1); err == nil {
		t.Fatal("accepted fractional index")
	}
	if _, err := m.AddCell(0, math.NaN()); err == nil {
		t.Fatal("accepted NaN")
	}
	if _, err := m.BlowBudget(); err == nil || !strings.Contains(err.Error(), "step limit") {
		t.Fatalf("expected step limit error, got %v", err)
	}
	// Fuel resets on the next call.
	got, err = m.AddCell(0, 1)
	if err != nil || got != 4 {
		t.Fatalf("AddCell after budget fault = %v, %v; want 4", got, err)
	}
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_test.go"), []byte(testSrc), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"vet", "./..."}, {"test", "-count=1", "./..."}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v failed: %v\n%s", args, err, out)
		}
	}
}
