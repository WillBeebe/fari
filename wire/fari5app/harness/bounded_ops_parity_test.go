package harness

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

const boundedOpsSrc = `fari 5
export application bounded_ops

export pure fn seq_append_2_3(s: Seq<Int64, 0, 4>) -> Result<Seq<Int64, 2, 3>, Unit>
  seq_append(s, 9)
end
export pure fn seq_concat_2_3(s: Seq<Int64, 0, 4>) -> Result<Seq<Int64, 2, 3>, Unit>
  seq_concat(s, s)
end

export pure fn set_intersect_1(a: Set<Int64, 4>, b: Set<Int64, 4>) -> Result<Set<Int64, 1>, Unit>
  set_intersect(a, b)
end
export pure fn set_diff_1(a: Set<Int64, 4>, b: Set<Int64, 4>) -> Result<Set<Int64, 1>, Unit>
  set_diff(a, b)
end
export pure fn set_intersect_plain(a: Set<Int64, 4>, b: Set<Int64, 4>) -> Set<Int64, 4>
  set_intersect(a, b)
end
export pure fn set_diff_plain(a: Set<Int64, 4>, b: Set<Int64, 4>) -> Set<Int64, 4>
  set_diff(a, b)
end

export pure fn scalar_slice_2_4(t: Utf8<0, 12>, a: UInt64, b: UInt64) -> Result<Utf8<2, 4>, Unit>
  str_scalar_slice(t, a, b)
end
export pure fn scalar_slice_plain(t: Utf8<0, 12>, a: UInt64, b: UInt64) -> Utf8<0, 12>
  str_scalar_slice(t, a, b)
end
export pure fn byte_slice_2_4(t: Utf8<0, 12>, a: UInt64, b: UInt64) -> Result<Utf8<2, 4>, Unit>
  str_byte_slice(t, a, b)
end
export pure fn byte_slice_plain(t: Utf8<0, 12>, a: UInt64, b: UInt64) -> Utf8<0, 12>
  str_byte_slice(t, a, b)
end
export pure fn bytes_slice_2_4(t: Bytes<0, 12>, a: UInt64, b: UInt64) -> Result<Bytes<2, 4>, Unit>
  bytes_slice(t, a, b)
end
export pure fn bytes_slice_plain(t: Bytes<0, 12>, a: UInt64, b: UInt64) -> Bytes<0, 12>
  bytes_slice(t, a, b)
end

export pure fn str_concat_2_4(t: Utf8<0, 12>) -> Result<Utf8<2, 4>, Unit>
  str_concat(t, t)
end
export pure fn str_join_2_4(t: Utf8<0, 12>) -> Result<Utf8<2, 4>, Unit>
  str_join([t, t], "")
end
export pure fn from_bytes_2_4(t: Bytes<0, 12>) -> Result<Utf8<2, 4>, Unit>
  from_bytes(t)
end
export pure fn bytes_concat_2_4(t: Bytes<0, 12>) -> Result<Bytes<2, 4>, Unit>
  bytes_concat(t, t)
end
export pure fn hex_encode_4_8(t: Bytes<0, 12>) -> Result<Utf8<4, 8>, Unit>
  hex_encode(t)
end
export pure fn hex_decode_2_4(t: Utf8<0, 12>) -> Result<Bytes<2, 4>, Unit>
  hex_decode(t)
end
`

// TestBoundedOpsParityAll5Targets runs every collection, text and bytes op whose length is
// checked at run time through eval, go, python, js and otp. A Result output is Ok only when
// the length is within Min and Max, and an inverted slice range is always a bounds failure.
func TestBoundedOpsParityAll5Targets(t *testing.T) {
	compiled, diags := frontend.Compile("bounded_ops.fari", []byte(boundedOpsSrc))
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile: %s", diags.Error())
	}

	ints := func(vs ...int64) []eval.Value {
		elems := make([]eval.Value, len(vs))
		for i, v := range vs {
			elems[i] = eval.Int64Val(v)
		}
		return elems
	}
	seq := func(vs ...int64) eval.Value { return eval.SeqVal(4, ints(vs...)...) }
	set := func(vs ...int64) eval.Value { return eval.SetVal(4, ints(vs...)...) }
	str := eval.StringVal
	raw := func(s string) eval.Value { return eval.BytesVal([]byte(s)) }
	ok := eval.ResultOk
	bad := eval.ResultErr(eval.UnitVal())
	const boundTrap, utf8Trap = "F5-BOUND", "F5-UTF8"

	type test struct {
		name string
		fn   string
		args []eval.Value
		want any // an eval.Value, or the trap code as a string
	}
	args := func(vs ...eval.Value) []eval.Value { return vs }
	tests := []test{
		{"below_min", "seq_append_2_3", args(seq()), bad},
		{"at_min", "seq_append_2_3", args(seq(1)), ok(seq(1, 9))},
		{"over_max", "seq_append_2_3", args(seq(1, 2, 3)), bad},
		{"below_min", "seq_concat_2_3", args(seq()), bad},
		{"at_min", "seq_concat_2_3", args(seq(1)), ok(seq(1, 1))},
		{"over_max", "seq_concat_2_3", args(seq(1, 2)), bad},

		{"empty", "set_intersect_1", args(set(1), set(2)), ok(set())},
		{"fits", "set_intersect_1", args(set(1, 2), set(2, 3)), ok(set(2))},
		{"over_max", "set_intersect_1", args(set(1, 2), set(1, 2)), bad},
		{"fits", "set_intersect_plain", args(set(1, 2), set(2, 3)), set(2)},
		{"empty", "set_diff_1", args(set(1), set(1)), ok(set())},
		{"fits", "set_diff_1", args(set(1, 2), set(2, 3)), ok(set(1))},
		{"over_max", "set_diff_1", args(set(1, 2), set(3)), bad},
		{"fits", "set_diff_plain", args(set(1, 2), set(2, 3)), set(1)},

		{"below_min", "str_concat_2_4", args(str("")), bad},
		{"at_min", "str_concat_2_4", args(str("a")), ok(str("aa"))},
		{"over_max", "str_concat_2_4", args(str("abc")), bad},
		{"below_min", "str_join_2_4", args(str("")), bad},
		{"at_min", "str_join_2_4", args(str("a")), ok(str("aa"))},
		{"over_max", "str_join_2_4", args(str("abc")), bad},
		{"below_min", "from_bytes_2_4", args(raw("a")), bad},
		{"at_min", "from_bytes_2_4", args(raw("ab")), ok(str("ab"))},
		{"over_max", "from_bytes_2_4", args(raw("abcde")), bad},
		{"below_min", "bytes_concat_2_4", args(raw("")), bad},
		{"at_min", "bytes_concat_2_4", args(raw("a")), ok(raw("aa"))},
		{"over_max", "bytes_concat_2_4", args(raw("abc")), bad},
		{"below_min", "hex_encode_4_8", args(raw("a")), bad},
		{"at_min", "hex_encode_4_8", args(raw("ab")), ok(str("6162"))},
		{"over_max", "hex_encode_4_8", args(raw("abcde")), bad},
		{"below_min", "hex_decode_2_4", args(str("61")), bad},
		{"at_min", "hex_decode_2_4", args(str("6162")), ok(raw("ab"))},
		{"over_max", "hex_decode_2_4", args(str("6162636465")), bad},
	}
	accent := args(str("aé"), eval.UInt64Val(0), eval.UInt64Val(2))
	tests = append(tests,
		test{"splits_char", "byte_slice_2_4", accent, bad},
		test{"splits_char", "byte_slice_plain", accent, utf8Trap},
		test{"counts_bytes", "scalar_slice_2_4", accent, ok(str("aé"))})
	for _, op := range []struct {
		name string
		val  func(string) eval.Value
	}{{"scalar_slice", str}, {"byte_slice", str}, {"bytes_slice", raw}} {
		for _, r := range []struct {
			name       string
			start, end uint64
			sub        string
			inBounds   bool
			inverted   bool
		}{
			{"inside", 1, 4, "bcd", true, false},
			{"end_past_len", 3, 99, "def", true, false},
			{"end_above_2_53", 3, 1<<53 + 1, "def", true, false},
			{"below_min", 1, 2, "b", false, false},
			{"both_past_len", 9, 99, "", false, false},
			{"over_max", 0, 5, "abcde", false, false},
			{"inverted", 4, 1, "", false, true},
			{"inverted_past_len", 99, 50, "", false, true},
		} {
			var unchecked any = op.val(r.sub)
			checked := bad
			if r.inBounds {
				checked = ok(op.val(r.sub))
			}
			if r.inverted {
				unchecked = boundTrap
			}
			in := args(op.val("abcdef"), eval.UInt64Val(r.start), eval.UInt64Val(r.end))
			tests = append(tests,
				test{r.name, op.name + "_2_4", in, checked},
				test{r.name, op.name + "_plain", in, unchecked})
		}
	}

	sp := testSpan("bounded_ops.fari", 1, 1)
	cases := make([]BatchCallCase, len(tests))
	for i, tc := range tests {
		cases[i] = BatchCallCase{Name: tc.fn + "/" + tc.name, FnName: tc.fn, Args: tc.args, Span: sp}
	}
	results, err := RunDifferentialBatch(compiled.Program, cases, &RunOptions{Targets: AllSupportedTargets()})
	if err != nil {
		t.Fatalf("RunDifferentialBatch: %v", err)
	}
	if len(results) != len(tests) {
		t.Fatalf("expected %d results, got %d", len(tests), len(results))
	}
	for i, tc := range tests {
		t.Run(cases[i].Name, func(t *testing.T) { checkParity(t, results[i], tc.want) })
	}
}

// checkParity requires the reference to give want, an eval.Value or a trap code, and every
// other target to agree with it.
func checkParity(t *testing.T, res BatchCaseResult, want any) {
	t.Helper()
	if len(res.Outcomes) != 5 {
		t.Fatalf("expected 5 outcomes, got %d", len(res.Outcomes))
	}
	ref := res.Outcomes[0]
	switch want := want.(type) {
	case string:
		if ref.Status != OutcomeTrap || ref.TrapCode != want {
			t.Fatalf("expected reference %s trap, got %+v", want, ref)
		}
	case eval.Value:
		if ref.Status != OutcomeOK || !sameValue(t, res.EvalValue, want) {
			t.Fatalf("unexpected reference value: %+v", ref)
		}
	default:
		t.Fatalf("bad expectation %T", want)
	}
	if !res.Matched {
		t.Fatalf("targets diverged: %s", res.Reason)
	}
}
