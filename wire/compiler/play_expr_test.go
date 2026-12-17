package compiler

import (
	"slices"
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
