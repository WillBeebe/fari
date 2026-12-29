package harness

import "testing"

// A generated value cannot show its declared type: an empty Seq does not say
// what it holds, None does not say what is missing, and text has no bounds.
func TestPropertyInputsKeepDeclaredTypes(t *testing.T) {
	program, _, _, err := CompileFariSource("declared.fari", []byte(`fari 5
export application declared

export record Item
  name: Utf8<1, 8>
end

export pure fn count(items: Seq<Item, 0, 4>, extra: Option<Item>, label: Utf8<1, 64>, key: Bytes<4, 4>) -> UInt64
  seq_len(items)
end

property bounded_inputs
  forall items: Seq<Item, 0, 4>
  forall extra: Option<Item>
  forall label: Utf8<1, 64>
  forall key: Bytes<4, 4>
  precondition str_byte_len(label) >= 1u64
  invariant count(items, extra, label, key) <= 4u64
  max_cases 16
end

property shrinks_to_empty
  forall items: Seq<Item, 0, 4>
  invariant seq_len(items) > 4u64
  max_cases 4
end
`))
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunProperty(program, program.Properties[0], 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Passed || result.CasesRun != 16 {
		t.Fatalf("passed=%v cases=%d: %s", result.Passed, result.CasesRun, result.Error)
	}
	// Shrinking must keep the types too, and still report the invariant, not a type error.
	result, err = RunProperty(program, program.Properties[1], 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Passed || result.Repro == nil || result.Repro.DivergentField != "invariant" || len(result.Repro.Inputs[0].Value.Elems) != 0 {
		t.Fatalf("unexpected failure report: %+v", result.Repro)
	}
}
