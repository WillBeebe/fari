package core

import (
	"fmt"
	"maps"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/core/internal/corepolicy"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Include combinations that cannot arise on well-formed fields. Reconciliation
// can see partially populated definitions when declarations refer to each other.
func TestDerivationPolicy(t *testing.T) {
	grants := []struct {
		name string
		want map[spec.PredicateKind]bool
	}{
		{"Data", map[spec.PredicateKind]bool{spec.PredData: true, spec.PredCopy: true, spec.PredDrop: true}},
		{"Copy", map[spec.PredicateKind]bool{spec.PredCopy: true, spec.PredDrop: true}},
		{"Drop", map[spec.PredicateKind]bool{spec.PredDrop: true}},
		{"Eq", map[spec.PredicateKind]bool{spec.PredEq: true}},
		{"Ord", map[spec.PredicateKind]bool{spec.PredOrd: true, spec.PredEq: true}},
	}
	for i, g := range grants {
		pred, ok := parsePredicateKind(g.name)
		if !ok || pred != spec.PredicateKind(g.name) {
			t.Fatalf("parsePredicateKind(%q) = %q, %t", g.name, pred, ok)
		}
		d, ok := parseDerivation(g.name)
		got := map[spec.PredicateKind]bool{}
		grantPredicates(got, d.Grants())
		if !ok || !maps.Equal(got, g.want) {
			t.Fatalf("opaque derivation of %s grants %v, want %v", g.name, got, g.want)
		}
		for mask := 0; mask < 32; mask++ {
			f := fieldFacts{
				missingData: mask&1 == 0, missingCopy: mask&2 == 0, missingDrop: mask&4 == 0,
				missingEq: mask&8 == 0, missingOrd: mask&16 == 0,
			}
			want := map[spec.PredicateKind]bool{}
			switch {
			case mask&1 != 0:
				maps.Copy(want, grants[0].want)
			case mask&2 != 0:
				maps.Copy(want, grants[1].want)
			case mask&4 != 0:
				maps.Copy(want, grants[2].want)
			}
			got := map[spec.PredicateKind]bool{}
			var c checker
			c.validateFieldDerives("record", "R", spec.Span{}, nil, f, got)
			if !maps.Equal(got, want) || len(c.diags) != 0 {
				t.Fatalf("automatic on %05b grants %v, want %v, diagnostics %v", mask, got, want, c.diags)
			}
			// Reconciliation must preserve prior grants and check the requested
			// predicate on the fields even if another predicate implied it.
			want[spec.PredDrop], got[spec.PredDrop] = true, true
			c.validateFieldDerives("choice", "C", spec.Span{}, []string{g.name}, f, got)
			if mask&(1<<i) != 0 {
				maps.Copy(want, g.want)
				if len(c.diags) != 0 {
					t.Fatalf("%s on %05b rejected: %v", g.name, mask, c.diags)
				}
			} else if len(c.diags) != 1 || c.diags[0].Code != spec.ErrKind || c.diags[0].Message != "choice C cannot derive "+g.name {
				t.Fatalf("%s on %05b should fail, got %v", g.name, mask, c.diags)
			}
			if !maps.Equal(got, want) {
				t.Fatalf("%s on %05b grants %v, want %v", g.name, mask, got, want)
			}
		}
	}
	for _, name := range []string{"", "eq", "Éq", "Extra"} {
		if _, ok := parsePredicateKind(name); ok {
			t.Errorf("accepted unknown predicate %q", name)
		}
		var c checker
		c.validateFieldDerives("record", "R", spec.Span{}, []string{name}, fieldFacts{}, nil)
		want := fmt.Sprintf("unknown derivable predicate %q on record R", name)
		if len(c.diags) != 1 || c.diags[0].Code != spec.ErrKind || c.diags[0].Message != want {
			t.Errorf("expected %s, got %v", want, c.diags)
		}
	}
}

func TestArithmeticPolicy(t *testing.T) {
	amount := arithmeticInput(spec.NewUInt())
	index := arithmeticInput(&spec.TFin{N: spec.NatConst(3)})
	instant := arithmeticInput(&spec.TInstant{Clock: "local"})
	boolean := arithmeticInput(&spec.TPrim{Kind: spec.PrimBool})
	operands := []arithmeticOperand{amount, index, instant, boolean}
	for _, tc := range []struct {
		op      string
		want    corepolicy.Arithmetic
		checked bool
	}{
		{"+", corepolicy.ArithmeticSum, false},
		{"-", corepolicy.ArithmeticDifference, false},
		{"*", corepolicy.ArithmeticProduct, false},
		{"/", corepolicy.ArithmeticQuotient, false},
		{"mod", corepolicy.ArithmeticRemainder, false},
		{"percent_of", corepolicy.ArithmeticPercentage, false},
		{"checked_add", corepolicy.ArithmeticSum, true},
		{"checked_sub", corepolicy.ArithmeticDifference, true},
		{"checked_mul", corepolicy.ArithmeticProduct, true},
		{"checked_div", corepolicy.ArithmeticQuotient, true},
		{"checked_percent", corepolicy.ArithmeticPercentage, true},
		{"checked_percent_of", corepolicy.ArithmeticPercentage, true},
		{"unknown", corepolicy.ArithmeticInvalid, false},
	} {
		for _, a := range operands {
			for _, b := range operands {
				want := corepolicy.ArithmeticInvalid
				switch {
				case a == instant && b == instant && tc.op == "-":
					want = corepolicy.ArithmeticElapsed
				case a == instant && b == amount && tc.op == "+":
					want = corepolicy.ArithmeticAdvance
				case a == amount && b == amount:
					want = tc.want
				case !tc.checked && (a == amount || a == index) && (b == amount || b == index):
					want = tc.want
				}
				got, err := corepolicy.ArithmeticRule(tc.op, a.kind, b.kind)
				if err != nil || got != want {
					t.Fatalf("%v %s %v: got %v (%v), want %v", a.kind, tc.op, b.kind, got, err, want)
				}
			}
		}
	}
}

func TestComparisonPolicy(t *testing.T) {
	for _, op := range []string{"==", "!=", "<", "<=", ">", ">="} {
		ordered := op != "==" && op != "!="
		for mask := 0; mask < 16; mask++ {
			refs, amounts, bytes, seqs := mask&1 != 0, mask&2 != 0, mask&4 != 0, mask&8 != 0
			want := corepolicy.CompareActionUnifyTypes
			switch {
			case refs && op == "==":
				want = corepolicy.CompareActionSameTokens
			case refs && op == "!=":
				want = corepolicy.CompareActionDifferentTokens
			case amounts:
				want = corepolicy.CompareActionUnifyDimensions
			case bytes:
				want = corepolicy.CompareActionCompareBytes
			case seqs:
				want = corepolicy.CompareActionCompareElements
			}
			got, err := corepolicy.ComparisonRule(op, refs, amounts, bytes, seqs)
			if err != nil || got.Action() != want || got.Ordered() != ordered {
				t.Fatalf("%s on %04b: got %v (%v), want %v ordered=%t", op, mask, got, err, want, ordered)
			}
		}
	}
}

// A failed dimension check may still have to collect further diagnostics
// (e.g. an unproved divisor). Preserve both the dimension and that distinction.
func TestQuantityDimensionPolicy(t *testing.T) {
	ms, bytes, pct := spec.DimBase(spec.DimBaseMS), spec.DimBase(spec.DimBaseBytes), spec.DimBase(spec.DimBasePercent)
	for _, tc := range []struct {
		op                string
		checked           bool
		left, right, want spec.Dim
		proceed           bool
		unitErrors        int
	}{
		{"+", false, ms, ms, ms, true, 0},
		{"+", false, ms, bytes, ms, false, 1},
		{"-", false, ms, bytes, ms, false, 1},
		{"checked_add", true, ms, bytes, ms, true, 1},
		{"checked_sub", true, ms, bytes, ms, true, 1},
		{"mod", false, ms, bytes, ms, true, 1},
		{"*", false, ms, bytes, ms.Mul(bytes), true, 0},
		{"checked_mul", true, ms, bytes, ms.Mul(bytes), true, 0},
		{"/", false, ms, bytes, ms.Div(bytes), true, 0},
		{"checked_div", true, ms, bytes, ms.Div(bytes), true, 0},
		{"percent_of", false, pct, ms, ms, true, 0},
		{"percent_of", false, pct, pct, pct, true, 1},
		{"percent_of", false, ms, pct, pct, true, 2},
		{"checked_percent", true, ms, pct, pct, true, 1},
		{"checked_percent_of", true, pct, pct, pct, true, 0},
	} {
		var c checker
		rule, err := corepolicy.ArithmeticRule(tc.op, corepolicy.OperandAmount, corepolicy.OperandAmount)
		if err != nil {
			t.Fatal(err)
		}
		got, proceed := c.quantityDimension(tc.op, rule, tc.checked, tc.left, tc.right, spec.Span{})
		if !got.Equal(tc.want) || proceed != tc.proceed || len(c.diags) != tc.unitErrors {
			t.Errorf("%s %s %s: got %v, proceed=%v, diagnostics=%v, want %v, proceed=%v, %d unit errors", tc.left, tc.op, tc.right, got, proceed, c.diags, tc.want, tc.proceed, tc.unitErrors)
		}
		for _, d := range c.diags {
			if d.Code != spec.ErrUnit {
				t.Errorf("unexpected diagnostic for %s: %s", tc.op, d)
			}
		}
	}
}
