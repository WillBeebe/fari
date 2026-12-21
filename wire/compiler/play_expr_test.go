package compiler

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
)

func playTokens(t *testing.T, s string) []tok {
	t.Helper()
	toks, err := lexLine(line{}, s)
	if err != nil {
		t.Fatal(err)
	}
	return toks
}

func TestPlayExpr(t *testing.T) {
	c := compiler{version: 2, lim: limits.V1}
	for _, tc := range []struct {
		src  string
		want []uint16
		fail string
	}{
		{"min(30s, (100% minus 25%) percent of 30s)", playNumber(22500), ""},
		{"max(2, (5 plus 2) times 2 divided by 4)", playNumber(3), ""},
		{"100% percent of 18446744073709551615", playNumber(^uint64(0)), ""},
		{"prefer 0 over 1 divided by 0", playNumber(0), ""},
		{"prefer 1 divided by 0 over 3 unless true == true", playNumber(3), ""},
		{`prefer "" over lower first of after "broken   NEXT   last"`, playASCII("next"), ""},
		{`after trim "   a b   c "`, playASCII("b c"), ""},
		{`count of "  a  b  c "`, playNumber(3), ""},
		{`best of "z" : 1, "a" : 1 by highest tiebreak lexical`, playASCII("a"), ""},
		{`best of "z" : 3, "a" : 3, "x" : 2 by lowest tiebreak fail`, playASCII("x"), ""},
		{`best of "z" : 3, "a" : 3 by lowest tiebreak fail`, nil, "tie in best of"},
		{"18446744073709551615 plus 1", nil, "integer overflow"},
		{"18446744073709551615 times 2", nil, "integer overflow"},
		{"101% percent of 18446744073709551615", nil, "integer overflow"},
		{"1 minus 2", nil, "integer underflow"},
		{"2 divided by 0", nil, "division by zero"},
		{"<00><01> plus 1", nil, "expected canonical unsigned integer"},
		{"lower <01>", nil, "expected printable ASCII"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			e, err := c.parseExprLine(line{}, playTokens(t, tc.src))
			if err != nil {
				t.Fatal(err)
			}
			got, err := new(player).eval(e)
			if tc.fail != "" {
				if err == nil || err.Error() != tc.fail {
					t.Fatalf("got %v, want %q", err, tc.fail)
				}
			} else if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestPlayConditions(t *testing.T) {
	c := compiler{version: 2, lim: limits.V1, sets: map[string]wordSet{
		"allowed": {members: []string{"red", "blue"}},
		"risky":   {isPhrases: true, members: []string{"race condition"}},
	}}
	p := player{sets: c.sets}
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{"<00><01> == <00><01> and <00><01> != 1", true},
		{"15 < 16 and 16 <= 16 and 16 > 15 and 16 >= 16", true},
		{"1s between 500ms and 1000ms", true},
		{"1 == 1 or 1 divided by 0 == 1", true},
		{`not empty "" and 1 divided by 0 == 1`, false},
		{`"red" in allowed and "red flag" starts allowed and "sky blue" ends allowed`, true},
		{`any "red green" in allowed and all "blue red" in allowed`, true},
		{`all "" in allowed`, false},
		{`none "" in allowed`, true},
		{`none "blue" in allowed`, false},
		{`"possible race condition" contains risky`, true},
	} {
		cd, err := c.parseCondLine(line{}, playTokens(t, tc.src))
		if err != nil {
			t.Fatalf("%s: %v", tc.src, err)
		}
		if got, err := p.test(cd); err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v, want %v", tc.src, got, err, tc.want)
		}
	}
}

func TestPlayMatchRow(t *testing.T) {
	c := compiler{version: 2, lim: limits.V1, sets: map[string]wordSet{
		"critical": {members: []string{"billing", "auth"}},
	}}
	p := player{sets: c.sets}
	var cells []matchCell
	for _, src := range []string{"_", "not in critical", "not empty", ">= 4", "between 1 and 3"} {
		parser := exprParser{c: &c, toks: playTokens(t, src)}
		cell, err := parser.parseCell(kindUntagged)
		if err != nil {
			t.Fatal(err)
		}
		cells = append(cells, cell)
	}
	cols := [][]uint16{nil, playASCII("lint"), playASCII("paths"), playNumber(4), playNumber(1)}
	if ok, err := p.matches(cols, cells); !ok || err != nil {
		t.Fatalf("row should match: %v", err)
	}
	cols[1], cols[4] = playASCII("auth"), nil
	if ok, err := p.matches(cols, cells); ok || err != nil {
		t.Fatalf("row should skip invalid last column: %v", err)
	}
}

func TestFoldAlgebraicIdentitiesAndTraceFolding(t *testing.T) {
	src := `fari 2
input n 7
a = (n plus 0) plus (0 plus 0)
b = (n minus 0) times 1
c = 1 times (n divided by 1)
d = (min(n, 3) times 0) plus (0 times count of "a b")
e = 100% percent of n
f = 0% percent of n
if (n >= 0 and (1 == 2))
    fail "dead"
end
if (n >= 0 or (1 == 1))
    grant e because "ok"
end
deny "bad"
`
	goSrc, err := CompileGo([]byte(src))
	if err != nil {
		t.Fatalf("CompileGo: %v", err)
	}
	out := string(goSrc)
	if strings.Contains(out, `fail "dead"`) || strings.Contains(out, `deny "bad"`) {
		t.Fatalf("pure && false or pure || true did not fold:\n%s", out)
	}
	if strings.Contains(out, "bits.Add64") || strings.Contains(out, "bits.Sub64") || strings.Contains(out, "bits.Mul64") || strings.Contains(out, "bits.Div64") {
		t.Fatalf("algebraic identities did not fold arithmetic ops:\n%s", out)
	}
	// Impure expressions must preserve runtime errors.
	impure := `fari 2
input n 7
x = (1 divided by 0) times 0
if (1 divided by 0 == 1 and 1 == 2)
    grant "unreachable"
end
grant "ok"
`
	impSrc, err := CompileGo([]byte(impure))
	if err != nil {
		t.Fatalf("CompileGo impure: %v", err)
	}
	if !strings.Contains(string(impSrc), `"division by zero"`) {
		t.Fatalf("impure * 0 or impure && false dropped division-by-zero check:\n%s", impSrc)
	}

	// -trace folding folds expressions while retaining TraceStep and TraceTest.
	traced, err := GenerateWithOptions([]byte(src), EmitOptions{Go: true, Format: true, Trace: true})
	if err != nil {
		t.Fatalf("GenerateWithOptions(Trace): %v", err)
	}
	tOut := string(traced.Go)
	if !strings.Contains(tOut, "stage.TraceStep(") || !strings.Contains(tOut, "stage.TraceTest(") {
		t.Fatalf("-trace dropped TraceStep/TraceTest:\n%s", tOut)
	}
	if strings.Contains(tOut, "bits.Add64") || strings.Contains(tOut, "bits.Mul64") {
		t.Fatalf("-trace did not fold algebraic identities:\n%s", tOut)
	}
}

func TestRefrainMutualSpecializationUnboxing(t *testing.T) {
	// Polymorphic recursive refrain creating mutually recursive refSpecs (f:wu <-> f:uu).
	src := `fari 2
input mode 1
refrain f(x, step) depth 6
    if step == 0
        return 42
    end
    if step == 1
        return f(1, 2)
    end
    return f(<01>, 0)
end
res = f(<01>, mode)
if res == 42
    grant "ok"
end
deny "bad"
`
	goSrc, err := CompileGo([]byte(src))
	if err != nil {
		t.Fatalf("CompileGo mutual spec: %v", err)
	}
	out := string(goSrc)
	if !strings.Contains(out, "func fari_ref_f_uu(depth int, p_x uint64, p_step uint64) (uint64, error)") ||
		!strings.Contains(out, "func fari_ref_f_wu(depth int, p_x []uint16, p_step uint64) (uint64, error)") {
		t.Fatalf("mutually recursive specializations were boxed instead of uint64:\n%s", out)
	}

	// Direct refCollector test covering mutual-recursion cycle A <-> B where B has no own base case.
	g := newTier1Go("fari_", "", nil, nil)
	var dA, dB *refrainDecl
	dA = &refrainDecl{
		name:      "a",
		params:    []string{"x"},
		depth:     4,
		recursive: true,
	}
	dB = &refrainDecl{
		name:      "b",
		params:    []string{"x"},
		depth:     4,
		recursive: true,
	}
	dA.body = []*instruction{
		{op: "if", cond: &cond{kind: condCmp, op: "==", left: &expr{kind: exprIdent, name: "x"}, right: litNumExpr(kindPlain, 0)}},
		{op: "return", expr: litNumExpr(kindPlain, 7)},
		{op: "end"},
		{op: "return", expr: &expr{kind: exprCall, name: "b", callTarget: dB, args: []*expr{{kind: exprIdent, name: "x"}}}},
	}
	dB.body = []*instruction{
		{op: "return", expr: &expr{kind: exprCall, name: "a", callTarget: dA, args: []*expr{litNumExpr(kindPlain, 0)}}},
	}
	rc := newRefCollector(g, false)
	sp := rc.ensureSpec(dA, []goRep{repUint64})
	if sp.retRep != repUint64 || rc.refMap[refSpecKey(dB, []goRep{repUint64})].retRep != repUint64 {
		t.Fatalf("mutual recursion unboxing failed: a=%v b=%v", sp.retRep, rc.refMap[refSpecKey(dB, []goRep{repUint64})].retRep)
	}
}

func BenchmarkPlayInSet(b *testing.B) {
	members := make([]string, 128)
	for i := range members {
		members[i] = fmt.Sprintf("word_%03d", i)
	}
	c := compiler{version: 2, lim: limits.V1, sets: map[string]wordSet{
		"large": {members: members},
	}}
	p := player{sets: c.sets}
	cd, err := c.parseCondLine(line{}, playTokens(&testing.T{}, `any "miss_a miss_b word_120" in large`))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		p.work = 0
		ok, err := p.test(cd)
		if err != nil || !ok {
			b.Fatal(ok, err)
		}
	}
}
