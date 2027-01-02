package schema_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/harness"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/schema"
)

const head = `fari 5
export application replies

profile name "replies" max_loop_steps 4096 max_alloc_bytes 65536 max_call_depth 32 allow_float64 true

`

// Every type that json_decode reads.
const everything = head + `
export choice Strategy json "string"
  keep
  nil_only
end

export choice Shape
  empty
  circle(radius: Fixed<2, 6>)
  box(width: UInt8, height: Int16)
  none
end

export record Limits
  tiny: Int8
  small: UInt16
  word: Int32
  wide: UInt32
  long: Int64
  huge: UInt64
  price: Fixed<3, 3>
  ratio: Float64
  at: Timestamp<ms>
  wait: Duration<s>
  text: Utf8<2, 5>
  hex: Bytes<1, 3>
end

export record Everything
  yes: Bool
  nothing: Unit
  scalar: JsonValue<1, 1>
  maybe: Option<Int8>
  left_out: Option<Strategy> omit_if_missing
  state: JsonPresence<Bool>
  renamed: Strategy json "strategy"
  shapes: Seq<Shape, 1, 3>
  pair: (Bool, Utf8<0, 4>)
  counts: Map<Utf8<1, 3>, UInt8, 2>
  outcome: Result<Limits, Strategy>
end
`

func compile(t *testing.T, src string) *ir.Program {
	t.Helper()
	res, diags := frontend.Compile("replies.fari", []byte(src))
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	return res.Program
}

// sample writes a random document that the schema allows.
func sample(r *rand.Rand, s map[string]any) string {
	if list, ok := s["anyOf"].([]any); ok {
		return sample(r, list[r.IntN(len(list))].(map[string]any))
	}
	between := func(low, high string, otherwise int) int {
		n, ok := s[high].(json.Number)
		if !ok {
			return r.IntN(otherwise)
		}
		to, _ := n.Int64()
		from := int64(0)
		if m, ok := s[low].(json.Number); ok {
			from, _ = m.Int64()
		}
		return int(from + r.Int64N(to-from+1))
	}
	switch s["type"] {
	case "null":
		return "null"
	case "boolean":
		return []string{"true", "false"}[r.IntN(2)]
	case "integer":
		choices := []string{"0", "7"}
		for _, k := range []string{"minimum", "maximum"} {
			if n, ok := s[k].(json.Number); ok {
				choices = append(choices, n.String())
			}
		}
		return choices[r.IntN(len(choices))]
	case "number":
		choices := []string{"0", "0.5", "-0.25", "1e-3"}
		for _, k := range []string{"minimum", "maximum"} {
			if n, ok := s[k].(json.Number); ok {
				choices = append(choices, n.String())
			}
		}
		return choices[r.IntN(len(choices))]
	case "string":
		if names, ok := s["enum"].([]any); ok {
			return fmt.Sprintf("%q", names[r.IntN(len(names))])
		}
		if p, ok := s["pattern"].(string); ok {
			var low, high int
			if _, err := fmt.Sscanf(p, "^([0-9a-f]{2}){%d,%d}$", &low, &high); err != nil {
				panic(err)
			}
			return `"` + strings.Repeat("0f", low+r.IntN(high-low+1)) + `"`
		}
		return `"` + strings.Repeat("x", between("minLength", "maxLength", 4)) + `"`
	case "array":
		var items []string
		if fixed, ok := s["prefixItems"].([]any); ok {
			for _, el := range fixed {
				items = append(items, sample(r, el.(map[string]any)))
			}
		} else {
			for range between("minItems", "maxItems", 3) {
				items = append(items, sample(r, s["items"].(map[string]any)))
			}
		}
		return "[" + strings.Join(items, ",") + "]"
	case "object":
		var parts []string
		if elem, ok := s["additionalProperties"].(map[string]any); ok {
			for i := range between("minProperties", "maxProperties", 3) {
				parts = append(parts, fmt.Sprintf("%q:%s", string(rune('a'+i)), sample(r, elem)))
			}
			return "{" + strings.Join(parts, ",") + "}"
		}
		required := fmt.Sprint(s["required"])
		for key, p := range s["properties"].(map[string]any) {
			if strings.Contains(required, key) || r.IntN(2) == 0 {
				parts = append(parts, fmt.Sprintf("%q:%s", key, sample(r, p.(map[string]any))))
			}
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	panic(fmt.Sprintf("no sample for %v", s))
}

func parse(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var s map[string]any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&s); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return s
}

func TestDecodersAcceptWhatTheSchemaAllows(t *testing.T) {
	for name, c := range map[string]struct {
		src     string
		targets []harness.TargetKind
	}{
		"all types":  {everything, []harness.TargetKind{harness.TargetEval, harness.TargetGo, harness.TargetPython, harness.TargetJS}},
		"no Float64": {strings.Replace(everything, "  ratio: Float64\n", "", 1), []harness.TargetKind{harness.TargetEval, harness.TargetOTP}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testDecoders(t, c.src, c.targets)
		})
	}
}

func testDecoders(t *testing.T, src string, targets []harness.TargetKind) {
	entries, err := schema.Emit(compile(t, src), schema.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.WithDecoders("replies.fari", []byte(src), entries); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 2))
	var cases []harness.BatchCallCase
	add := func(name, doc string) {
		cases = append(cases, harness.BatchCallCase{Name: doc, FnName: "accepts_" + name, Args: []eval.Value{eval.StringVal(doc)}})
	}
	for _, e := range entries {
		src += fmt.Sprintf("\nexport fn accepts_%s(raw: Utf8<0, 4096>) -> Bool\n  match json_decode<%s, Unit>(raw)\n    Ok(_) -> true\n    Err(_) -> false\n  end\nend\n", e.Name, e.Type)
		for range 100 {
			add(e.Name, sample(r, parse(t, e.Schema)))
		}
	}
	allowed := len(cases)
	// Documents just outside. Each breaks one rule of the schema.
	for name, docs := range map[string][]string{
		"strategy": {`"Keep"`, `null`, `{"variant":"keep"}`},
		"shape":    {`"empty"`, `{"variant":"square"}`, `{"variant":"circle"}`, `{"variant":"box","width":256,"height":0}`, `{"radius":1}`},
	} {
		for _, doc := range docs {
			add(name, doc)
		}
	}
	results, err := harness.RunDifferentialBatch(compile(t, src), cases, &harness.RunOptions{Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	for i, res := range results {
		if !res.Matched {
			t.Errorf("%s %s: %s", res.Case.FnName, res.Case.Name, res.Reason)
		}
		if ok := strings.Contains(res.Outcomes[0].ValueJSON, "true"); ok != (i < allowed) {
			t.Errorf("%s %s: %s", res.Case.FnName, res.Case.Name, res.Outcomes[0].ValueJSON)
		}
	}
}

func TestSchemaKeepsOrderAndLeavesOutLimits(t *testing.T) {
	prog := compile(t, head+`
choice Strategy json "string"
  nil_only
  keep
end

export record BoolParams
  param: Utf8<1, 64>
  value: Bool
  reason: Option<Utf8<0, 2048>> omit_if_missing
  strategy: Strategy
end
`)
	for _, c := range []struct {
		shape bool
		want  string
	}{
		{true, `{"type":"object","additionalProperties":false,"required":["param","value","strategy"],"properties":{"param":{"type":"string"},"value":{"type":"boolean"},"reason":{"type":"string"},"strategy":{"type":"string","enum":["nil_only","keep"]}}}`},
		{false, `{"type":"object","additionalProperties":false,"required":["param","value","strategy"],"properties":{"param":{"type":"string","minLength":1,"maxLength":64},"value":{"type":"boolean"},"reason":{"type":"string","maxLength":2048},"strategy":{"type":"string","enum":["nil_only","keep"]}}}`},
	} {
		entries, err := schema.Emit(prog, schema.Options{ShapeOnly: c.shape})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name != "bool_params" || string(entries[0].Schema) != c.want {
			t.Errorf("shape %v: got %s", c.shape, schema.Document(entries))
		}
	}
}

func TestSchemaRefusesWhatJSONCannotHold(t *testing.T) {
	for _, c := range []struct{ decl, types, want string }{
		{"export record A\n  f: Map<Int64, Bool, 4>\nend", "", "needs text keys"},
		{"export record A\n  x: Bool json \"k\"\n  y: Bool json \"k\"\nend", "", `two fields are written as "k"`},
		{"export record A\n  q: PQueue<Bool, Int64, asc, 4>\nend", "", "has no JSON form"},
		{"export record A\n  x: Bool\nend", "B", `no type named "B"`},
		{"record A\n  x: Bool\nend", "", "no exported record or choice"},
	} {
		_, err := schema.Emit(compile(t, head+c.decl+"\n"), schema.Options{Types: strings.Fields(c.types)})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.decl, err, c.want)
		}
	}
}

func TestDecodersKeepTheProgramsOwn(t *testing.T) {
	src := head + "export record A\n  x: Bool\nend\n\nexport pure fn decode_a(raw: Utf8<0, 8>) -> Bool\n  raw == \"yes\"\nend\n"
	entries, err := schema.Emit(compile(t, src), schema.Options{})
	if err != nil {
		t.Fatal(err)
	}
	prog, err := schema.WithDecoders("replies.fari", []byte(src), entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(prog.Functions) != 1 || prog.LookupFunc("decode_a").Return.Kind != ir.TypeBool {
		t.Errorf("decode_a was replaced: %v", prog.Functions)
	}
	if string(prog.Source.Bytes) != src {
		t.Error("the generated code does not name the file as written")
	}
}

func TestSnakeCase(t *testing.T) {
	for in, want := range map[string]string{"InferenceImages": "inference_images", "JSONValue": "json_value", "already_snake": "already_snake", "A": "a", "Ab_Cd": "ab_cd", "V2": "v2"} {
		if got := schema.SnakeCase(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
