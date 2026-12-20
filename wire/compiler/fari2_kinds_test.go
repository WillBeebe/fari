package compiler

import (
	"fmt"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/limits"
)

var inferredKinds = []valKind{kindUntagged, kindPlain, kindPercent, kindDuration, kindCount, kindSize, kindText, kindBool}

// Freeze the pre-bootstrap results for all 5 × 8 × 8 arithmetic cases,
// including which operand wins when both are invalid.
func TestBinaryKindPolicy(t *testing.T) {
	const u, n, p, d, c, s = kindUntagged, kindPlain, kindPercent, kindDuration, kindCount, kindSize
	const x valKind = 255 // invalid pair
	// Rows and columns follow inferredKinds. Text and bool always give
	// operand errors before consulting the numeric table.
	type matrix [6][6]valKind
	add := matrix{
		{u, n, p, d, c, s}, {n, n, x, x, x, x}, {p, x, p, x, x, x},
		{d, x, x, d, x, x}, {c, x, x, x, c, x}, {s, x, x, x, x, s},
	}
	tables := map[string]matrix{
		"plus": add, "minus": add,
		"times": {
			{u, u, p, d, c, s}, {u, n, p, d, c, s}, {p, p, x, x, x, x},
			{d, d, x, x, x, x}, {c, c, x, x, x, x}, {s, s, x, x, x, x},
		},
		"divided by": {
			{u, u, u, u, u, u}, {u, n, x, x, x, x}, {u, p, n, x, x, x},
			{u, d, x, n, x, x}, {u, c, x, x, n, x}, {u, s, x, x, x, n},
		},
		"percent of": {
			{u, n, p, d, c, s}, {u, n, p, d, c, s}, {u, n, p, d, c, s},
			{x, x, x, x, x, x}, {x, x, x, x, x, x}, {x, x, x, x, x, x},
		},
	}
	parser := exprParser{line: line{num: 57}}
	for op, table := range tables {
		for i, a := range inferredKinds {
			for j, b := range inferredKinds {
				want := kindUntagged
				var diag error
				switch {
				case i >= len(table):
					diag = parser.line.err("operator %s cannot use %s", op, a)
				case j >= len(table):
					diag = parser.line.err("operator %s cannot use %s", op, b)
				case table[i][j] != x:
					want = table[i][j]
				case op == "times":
					diag = parser.line.err("operator times cannot multiply %s and %s", a, b)
				case op == "divided by":
					diag = parser.line.err("operator divided by cannot divide %s by %s", a, b)
				case op == "percent of":
					diag = parser.line.err("operator percent of requires percent or plain left operand, got %s", a)
				default:
					diag = parser.line.err("operator %s cannot combine %s and %s", op, a, b)
				}
				got, err := parser.checkBinKind(op, a, b)
				if got != want || fmt.Sprint(err) != fmt.Sprint(diag) {
					t.Errorf("%s %s %s got %s, %v, want %s, %v", a, op, b, got, err, want, diag)
				}
			}
		}
	}
}

func TestComparisonKindPolicy(t *testing.T) {
	parser := exprParser{line: line{num: 37}}
	for _, op := range []string{"==", "!=", "<", "<=", ">", ">="} {
		ordered := op != "==" && op != "!="
		for _, a := range inferredKinds {
			for _, b := range inferredKinds {
				var exprDiag, actorDiag error
				if ordered && (a == kindText || b == kindText || a == kindBool || b == kindBool) {
					name := "bool"
					if a == kindText || b == kindText {
						name = "text"
					}
					exprDiag = parser.line.err("operator %s cannot compare %s", op, name)
					actorDiag = parser.line.err("ordered comparison %s requires numeric operands", op)
				} else if a != kindUntagged && b != kindUntagged && a != b {
					exprDiag = parser.line.err("operator %s cannot compare %s and %s", op, a, b)
					actorDiag = parser.line.err("cannot compare %s with %s", a, b)
				}
				if got := parser.checkCmpKinds(op, a, b); fmt.Sprint(got) != fmt.Sprint(exprDiag) {
					t.Errorf("%s %s %s got %v, want %v", a, op, b, got, exprDiag)
				}
				if got := checkActorCmpKinds(parser.line, op, a, b); fmt.Sprint(got) != fmt.Sprint(actorDiag) {
					t.Errorf("actor %s %s %s got %v, want %v", a, op, b, got, actorDiag)
				}
			}
		}
	}
}

func TestInferredKindPolicy(t *testing.T) {
	parser := exprParser{line: line{num: 9}}
	c := compiler{lim: limits.V1}
	for _, k := range inferredKinds {
		if k >= 16 {
			t.Errorf("kind %s cannot fit in a refrain cache key", k)
		}
		width := 16
		switch k {
		case kindBool:
			width = 1
		case kindUntagged, kindText:
			width = c.lim.InputSymbols
		}
		if c.valueCountForKind(k) != width || k.canInspectText() != (k == kindText || k == kindUntagged) ||
			k.canBeMessage() != (k != kindBool) || k.canBeThreshold() != (k == kindPlain || k == kindUntagged) {
			t.Errorf("unexpected eligibility or width for %s", k)
		}
		for _, b := range inferredKinds {
			for _, d := range inferredKinds {
				kinds := []valKind{k, b, d}
				for _, numeric := range []bool{false, true} {
					want := kindUntagged
					var diag error
					for _, arg := range kinds {
						if arg == kindUntagged {
							continue
						}
						if numeric && (arg == kindText || arg == kindBool) {
							diag = parser.line.err("operator test cannot use %s", arg)
							break
						}
						if want != kindUntagged && arg != want {
							diag = parser.line.err("operator test cannot combine %s and %s", want, arg)
							break
						}
						want = arg
					}
					if diag != nil {
						want = kindUntagged
					}
					got, err := parser.unifyKinds("test", numeric, kinds)
					if got != want || fmt.Sprint(err) != fmt.Sprint(diag) {
						t.Errorf("unify %v numeric=%t got %s, %v, want %s, %v", kinds, numeric, got, err, want, diag)
					}
				}
			}
		}
	}
}

func TestUnitTableAcrossEditions(t *testing.T) {
	for _, tc := range []struct {
		suffix string
		kind   valKind
		factor uint64
	}{
		{"%", kindPercent, 1}, {"ms", kindDuration, 1}, {"s", kindDuration, 1000},
		{"m", kindDuration, 60000}, {"h", kindDuration, 3600000}, {"d", kindDuration, 86400000},
		{"k", kindCount, 1000}, {"M", kindCount, 1000000}, {"G", kindCount, 1000000000},
		{"KiB", kindSize, 1 << 10}, {"MiB", kindSize, 1 << 20}, {"GiB", kindSize, 1 << 30},
	} {
		raw := "2" + tc.suffix
		kind, n, _, err := parseNumberOrUnit(line{}, raw)
		if err != nil || kind != tc.kind || n != 2*tc.factor {
			t.Errorf("Fari 2/3 %s got %s, %d, %v", raw, kind, n, err)
		}
		wantDim := spec.DimOne()
		switch tc.kind {
		case kindPercent:
			wantDim = spec.DimBase(spec.DimBasePercent)
		case kindSize:
			wantDim = spec.DimBase(spec.DimBaseBytes)
		case kindDuration:
			wantDim = spec.DimBase(spec.DimBaseMS)
			if got, err := parseDuration(line{}, raw); err != nil || got != time.Duration(2*tc.factor)*time.Millisecond {
				t.Errorf("actor %s got %s, %v", raw, got, err)
			}
		}
		val, dim, diag := bounds.ParseUnitLiteral("2", tc.suffix, spec.Span{})
		if diag != nil || !dim.Equal(wantDim) || val.Uint64() != 2*tc.factor {
			t.Errorf("Fari 4 %s got %v %v, %v", raw, val, dim, diag)
		}
	}
}
