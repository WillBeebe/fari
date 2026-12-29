package harness

import (
	"os"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

// Compare both the decision and the wire value with independent expectations.
// A lossy decode/encode pair can otherwise agree on the wrong representation.
func TestJSONPresenceParity(t *testing.T) {
	const path = "testdata/optional_flag.fari"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	compiled, diags := frontend.Compile(path, src)
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	var cases []BatchCallCase
	var want []eval.Value
	for _, tc := range []struct {
		name, raw string
		tag       int64
	}{
		{"missing", `{}`, 0},
		{"null", `{"flag":null}`, 1},
		{"false", `{"flag":false}`, 2},
		{"true", `{"flag":true}`, 3},
	} {
		args := []eval.Value{eval.StringVal(tc.raw)}
		cases = append(cases,
			BatchCallCase{Name: tc.name + "/classify", FnName: "classify", Args: args},
			BatchCallCase{Name: tc.name + "/roundtrip", FnName: "roundtrip", Args: args},
		)
		want = append(want, eval.ResultOk(eval.Int64Val(tc.tag)), eval.ResultOk(eval.StringVal(tc.raw)))
	}
	results, err := RunDifferentialBatch(compiled.Program, cases, &RunOptions{Targets: AllSupportedTargets()})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != len(cases) {
		t.Fatalf("got %d results for %d calls", len(results), len(cases))
	}
	for i, r := range results {
		t.Run(cases[i].Name, func(t *testing.T) { checkParity(t, r, want[i]) })
	}
}
