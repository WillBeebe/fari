package harness

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Programs that faric hunt found the backends disagreeing on. want is part of
// the answer the reference must give: a value, or the code of a trap.
type agreementCase struct {
	fn   string
	args []eval.Value
	want string
}

func checkAgreement(t *testing.T, functions string, targets []TargetKind, cases []agreementCase) {
	t.Helper()
	prog := compileFor(t, "agreement.fari", `fari 5
export application agreement

profile name "agreement" max_loop_steps 65536 max_alloc_bytes 1048576 max_call_depth 24 allow_float64 true
`+functions)
	calls := make([]BatchCallCase, len(cases))
	for i, c := range cases {
		calls[i] = BatchCallCase{Name: c.fn, FnName: c.fn, Args: c.args}
	}
	for i, r := range requireAgreement(t, prog, calls, &RunOptions{Targets: targets}) {
		ref := r.Outcomes[0]
		if got := ref.ValueJSON + ref.TrapCode; !strings.Contains(got, cases[i].want) {
			t.Errorf("case %d %s: evaluator returned %s, want it to contain %s", i, cases[i].fn, got, cases[i].want)
		}
		for _, o := range r.Outcomes {
			if o.Status == OutcomeUnsupported {
				t.Errorf("case %d %s: not compared on %s: %s", i, cases[i].fn, o.Target, o.Error)
			}
		}
	}
}

var allTargets = []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetOTP}

func TestTimeArithmeticAgrees(t *testing.T) {
	ms := func(n int64) eval.Value { return eval.DurationVal(n, ir.TimeMS) }
	at := func(n int64) eval.Value { return eval.TimestampVal(n, ir.TimeMS) }
	n, b := eval.Int64Val, eval.BoolVal
	checkAgreement(t, `
export pure fn dur_add(a: Duration<ms>, b: Duration<ms>) -> Duration<ms>
  a.add(b)
end
export pure fn dur_sub(a: Duration<ms>, b: Duration<ms>) -> Duration<ms>
  a.sub(b)
end
export pure fn dur_mul(a: Duration<ms>, b: Int64) -> Duration<ms>
  a.mul(b)
end
export pure fn dur_div(a: Duration<ms>, b: Int64) -> Duration<ms>
  a.div(b)
end
export pure fn ts_add(a: Timestamp<ms>, b: Duration<ms>) -> Timestamp<ms>
  a.add(b)
end
export pure fn ts_sub(a: Timestamp<ms>, b: Duration<ms>) -> Timestamp<ms>
  a.sub(b)
end
export pure fn ts_diff(a: Timestamp<ms>, b: Timestamp<ms>) -> Duration<ms>
  a.diff(b)
end
export pure fn dur_ns(a: Duration<ms>) -> Duration<ns>
  a as Duration<ns>
end
export pure fn dur_ns_result(a: Duration<ms>) -> Result<Duration<ns>, Unit>
  a as Result<Duration<ns>, Unit>
end
export pure fn cmp_if(a: Timestamp<ms>, b: Timestamp<ms>, first: Bool) -> Int8
  a.compare(if first then a else b end)
end
export pure fn cmp_match(a: Timestamp<ms>, b: Option<Timestamp<ms>>) -> Int8
  (match b
    Some(v) -> v
    None -> a
  end).compare(a)
end
`, allTargets, []agreementCase{
		{"dur_add", []eval.Value{ms(math.MaxInt64), ms(0)}, `"9223372036854775807"`},
		{"dur_add", []eval.Value{ms(math.MaxInt64), ms(1)}, "F5-ARITH-OVERFLOW"},
		{"dur_sub", []eval.Value{ms(math.MinInt64), ms(0)}, `"-9223372036854775808"`},
		{"dur_sub", []eval.Value{ms(math.MinInt64), ms(1)}, "F5-ARITH-OVERFLOW"},
		{"dur_mul", []eval.Value{ms(math.MaxInt64), n(2)}, "F5-ARITH-OVERFLOW"},
		{"dur_mul", []eval.Value{ms(-3), n(2)}, `"-6"`},
		{"dur_div", []eval.Value{ms(math.MinInt64), n(-1)}, "F5-ARITH-OVERFLOW"},
		{"dur_div", []eval.Value{ms(-7), n(2)}, `"-3"`},
		{"dur_div", []eval.Value{ms(1), n(0)}, "F5-DIV-ZERO"},
		{"ts_add", []eval.Value{at(math.MaxInt64), ms(1)}, "F5-ARITH-OVERFLOW"},
		{"ts_sub", []eval.Value{at(math.MinInt64), ms(1)}, "F5-ARITH-OVERFLOW"},
		{"ts_diff", []eval.Value{at(math.MaxInt64), at(-1)}, "F5-ARITH-OVERFLOW"},
		{"ts_diff", []eval.Value{at(5), at(7)}, `"-2"`},
		{"dur_ns", []eval.Value{ms(math.MaxInt64)}, "F5-ARITH-OVERFLOW"},
		{"dur_ns", []eval.Value{ms(2)}, `"2000000"`},
		{"dur_ns_result", []eval.Value{ms(math.MaxInt64)}, `"ok":false`},
		{"dur_ns_result", []eval.Value{ms(2)}, `"2000000"`},
		{"cmp_if", []eval.Value{at(1), at(2), b(true)}, `"0"`},
		{"cmp_if", []eval.Value{at(1), at(2), b(false)}, `"-1"`},
		{"cmp_match", []eval.Value{at(1), eval.OptionSome(at(2))}, `"1"`},
		{"cmp_match", []eval.Value{at(1), eval.OptionNone()}, `"0"`},
	})
}

func TestEvaluationOrderAgrees(t *testing.T) {
	n, zero := eval.UInt8Val, eval.UInt8Val(0)
	one := eval.SeqVal(3, n(1))
	overflow, div := "F5-ARITH-OVERFLOW", "F5-DIV-ZERO"
	// late(a, b) is a value whose code has to run as statements in every
	// backend, and which divides by b. What stands to its left must go first.
	const late = `(repeat max_iters 3 with i: UInt8 = 0u8, m: UInt8 = a / b do
    if i >= 2u8 then
      break m
    end
    continue(i + 1u8, m)
  end)`
	checkAgreement(t, strings.ReplaceAll(`
record Pair
  x: UInt8
  y: UInt8
end
pure fn pick(x: UInt8) -> UInt64
  x as UInt64
end
pure fn add(x: UInt8, y: UInt8) -> UInt8
  x + y
end
export pure fn fallback(a: UInt8, b: UInt8) -> UInt8
  unwrap_or(Some(1u8), a / b)
end
export pure fn fallback_unused(a: UInt8, b: UInt8) -> UInt8
  unwrap_or(Some(b), a)
end
export pure fn fallback_used(a: UInt8, b: UInt8) -> UInt8
  let s: Seq<UInt8, 0, 3> = [a]
  unwrap_or(s.get(b as UInt64), a - 1u8)
end
export pure fn sort_key(s: Seq<UInt8, 0, 3>, b: UInt8) -> Seq<UInt8, 0, 3>
  s.sort(key: fn(x: UInt8) -> UInt8 => x / b)
end
export pure fn in_binary(a: UInt8, b: UInt8) -> UInt8
  a - 1u8 + LATE
end
export pure fn in_compare(a: UInt8, b: UInt8) -> Bool
  a - 1u8 < LATE
end
export pure fn in_call(a: UInt8, b: UInt8) -> UInt8
  add(a - 1u8, LATE)
end
export pure fn in_seq(a: UInt8, b: UInt8) -> Seq<UInt8, 0, 3>
  [a - 1u8, a, LATE]
end
export pure fn in_tuple(a: UInt8, b: UInt8) -> (UInt8, UInt8)
  (a - 1u8, LATE)
end
export pure fn in_record(a: UInt8, b: UInt8) -> Pair
  Pair { x: a - 1u8, y: LATE }
end
export pure fn in_method(a: UInt8, b: UInt8) -> Bool
  let s: Set<UInt8, 3> = set_new()
  let t: Set<UInt8, 4> = s.add(a)
  t.has(LATE)
end
export pure fn swapped(a: UInt8, b: UInt8) -> Bool
  let s: Set<UInt8, 3> = set_new()
  (if a - 1u8 > 0u8 then s.add(3u8) else s.add(4u8) end).has(a / b)
end
export pure fn in_get(a: UInt8, b: UInt8) -> Option<UInt8>
  [a - 1u8].get(pick(LATE))
end
`, "LATE", late), allTargets, []agreementCase{
		{"fallback", []eval.Value{n(1), zero}, div},
		{"fallback", []eval.Value{n(1), n(1)}, `"1"`},
		{"fallback_unused", []eval.Value{n(4), n(3)}, `"3"`},
		{"fallback_used", []eval.Value{n(4), n(3)}, `"3"`},
		{"fallback_used", []eval.Value{zero, zero}, overflow},
		{"sort_key", []eval.Value{one, zero}, div},
		{"sort_key", []eval.Value{one, n(1)}, `"1"`},
		{"sort_key", []eval.Value{eval.SeqVal(3), zero}, `[]`},
		{"in_binary", []eval.Value{zero, zero}, overflow},
		{"in_binary", []eval.Value{n(6), n(2)}, `"8"`},
		{"in_compare", []eval.Value{zero, zero}, overflow},
		{"in_compare", []eval.Value{n(1), n(1)}, `true`},
		{"in_call", []eval.Value{zero, zero}, overflow},
		{"in_call", []eval.Value{n(6), n(2)}, `"8"`},
		{"in_seq", []eval.Value{zero, zero}, overflow},
		{"in_seq", []eval.Value{n(6), n(2)}, `"3"`},
		{"in_tuple", []eval.Value{zero, zero}, overflow},
		{"in_record", []eval.Value{zero, zero}, overflow},
		{"in_record", []eval.Value{n(6), n(2)}, `"3"`},
		{"in_method", []eval.Value{n(1), n(1)}, `true`},
		{"swapped", []eval.Value{zero, zero}, overflow},
		{"swapped", []eval.Value{n(3), n(1)}, `true`},
		{"in_get", []eval.Value{zero, zero}, overflow},
		{"in_get", []eval.Value{n(1), n(2)}, `"0"`},
	})
}

func TestTextAndIndexAgree(t *testing.T) {
	s, idx := eval.StringVal, eval.UInt64Val
	cases := []agreementCase{
		{"get_big", []eval.Value{eval.SeqVal(3, eval.UInt8Val(1))}, `"some":false`},
		{"byte_big", []eval.Value{s("ab")}, `"some":false`},
		{"raw_big", []eval.Value{eval.BytesVal([]byte{1})}, `"some":false`},
		{"get", []eval.Value{eval.SeqVal(3, eval.UInt8Val(1)), idx(0)}, `"1"`},
		{"get", []eval.Value{eval.SeqVal(3, eval.UInt8Val(1)), idx(math.MaxUint64)}, `"some":false`},
		{"trim", []eval.Value{s("\u00a0\u3000 a\u3000b \u2028")}, `"a` + "\u3000" + `b"`},
		{"trim", []eval.Value{s("\u3000")}, `""`},
	}
	// Every character Unicode calls white space, and the ones often mistaken for it.
	for _, r := range "\t\n\v\f\r\u0085\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2029\u202f\u205f" {
		cases = append(cases, agreementCase{"trim", []eval.Value{s(string(r) + "a" + string(r))}, `"a"`})
	}
	for _, r := range "\x00\x1c\x1f\u180e\u200b\u200e\u2060\ufeff" {
		cases = append(cases, agreementCase{"trim", []eval.Value{s(string(r) + "a")}, `a"`})
		cases = append(cases, agreementCase{"trim_len", []eval.Value{s(string(r) + "a")}, `"2"`})
	}
	checkAgreement(t, `
export pure fn get_big(s: Seq<UInt8, 0, 3>) -> Option<UInt8>
  s.get(9223372036854775808u64)
end
export pure fn get(s: Seq<UInt8, 0, 3>, i: UInt64) -> Option<UInt8>
  s.get(i)
end
export pure fn byte_big(s: Utf8<0, 32>) -> Option<UInt8>
  s.byte_at(18446744073709551615u64)
end
export pure fn raw_big(s: Bytes<0, 4>) -> Option<UInt8>
  s.at(18446744073709551615u64)
end
export pure fn trim(s: Utf8<0, 64>) -> Utf8<0, 64>
  s.trim()
end
export pure fn trim_len(s: Utf8<0, 64>) -> UInt64
  s.trim().scalar_len()
end
`, allTargets, cases)
}

func TestPriorityQueueOfPairsAgrees(t *testing.T) {
	checkAgreement(t, `
pure fn filled(empty: Bool) -> PQueue<(Int32, Int16), UInt64, asc, 3>
  let q: PQueue<(Int32, Int16), UInt64, asc, 3> = pqueue_new()
  let r: Result<PQueue<(Int32, Int16), UInt64, asc, 3>, Unit> = q.push((7i32, 8i16), 2u64)
  if empty then q else match r
    Ok(m) -> m
    Err(_) -> q
  end end
end
export pure fn peek_item(empty: Bool) -> Option<(Int32, Int16)>
  filled(empty).peek()
end
export pure fn peek_both(empty: Bool) -> Option<((Int32, Int16), UInt64)>
  filled(empty).peek()
end
export pure fn pop_item(empty: Bool) -> Option<(Int32, Int16)>
  let r: Option<((Int32, Int16), PQueue<(Int32, Int16), UInt64, asc, 3>)> = filled(empty).pop()
  match r
    Some(x) -> Some(x.0)
    None -> None
  end
end
export pure fn pop_both(empty: Bool) -> Option<((Int32, Int16), UInt64)>
  let r: Option<(((Int32, Int16), UInt64), PQueue<(Int32, Int16), UInt64, asc, 3>)> = filled(empty).pop()
  match r
    Some(x) -> Some(x.0)
    None -> None
  end
end
export pure fn pop_left(empty: Bool) -> (Option<(Int32, Int16)>, UInt64)
  let r: (Option<(Int32, Int16)>, PQueue<(Int32, Int16), UInt64, asc, 3>) = filled(empty).pop()
  (r.0, r.1.len())
end
export pure fn pop_only(empty: Bool) -> Option<(Int32, Int16)>
  filled(empty).pop()
end
`, allTargets, []agreementCase{
		{"peek_item", []eval.Value{eval.BoolVal(false)}, `[{"kind":"int","v":"7"},{"kind":"int","v":"8"}]`},
		{"peek_item", []eval.Value{eval.BoolVal(true)}, `"some":false`},
		{"peek_both", []eval.Value{eval.BoolVal(false)}, `"2"`},
		{"pop_item", []eval.Value{eval.BoolVal(false)}, `[{"kind":"int","v":"7"},{"kind":"int","v":"8"}]`},
		{"pop_item", []eval.Value{eval.BoolVal(true)}, `"some":false`},
		{"pop_both", []eval.Value{eval.BoolVal(false)}, `"2"`},
		{"pop_left", []eval.Value{eval.BoolVal(false)}, `"0"`},
		{"pop_left", []eval.Value{eval.BoolVal(true)}, `"some":false`},
		{"pop_only", []eval.Value{eval.BoolVal(false)}, `[{"kind":"int","v":"7"},{"kind":"int","v":"8"}]`},
	})
}

func TestJSONCollectionsAgree(t *testing.T) {
	var cases []agreementCase
	for _, c := range [][3]string{
		{"as_set", `[]`, `"ok":true`}, {"as_set", `[2,1,2,1]`, `"items":[{"kind":"int","v":"1"},{"kind":"int","v":"2"}]`},
		{"as_set", `[1,2,3]`, `"ok":false`}, {"as_set", `[-1]`, `"ok":false`}, {"as_set", `{}`, `"ok":false`}, {"as_set", `[1`, `"ok":false`},
		{"as_queue", `[]`, `"ok":true`}, {"as_queue", `[2,1]`, `[{"kind":"int","v":"2"},{"kind":"int","v":"1"}]`},
		{"as_queue", `[2,2]`, `"ok":true`}, {"as_queue", `[1,2,3]`, `"ok":false`}, {"as_queue", `"a"`, `"ok":false`},
		{"nested", `[[2,1],[1,2]]`, `"ok":true`}, {"nested", `[[2,1],[1]]`, `"ok":false`},
	} {
		cases = append(cases, agreementCase{c[0], []eval.Value{eval.StringVal(c[1])}, c[2]})
	}
	cases = append(cases, agreementCase{"round_trip", []eval.Value{eval.UInt8Val(3)}, `"v":"3"`})
	checkAgreement(t, `
export pure fn as_set(s: Utf8<0, 32>) -> Result<Set<UInt8, 2>, Unit>
  json_decode<Set<UInt8, 2>>(s)
end
export pure fn as_queue(s: Utf8<0, 32>) -> Result<Queue<UInt8, 2>, Unit>
  json_decode<Queue<UInt8, 2>>(s)
end
export pure fn nested(s: Utf8<0, 32>) -> Result<Set<(UInt8, UInt8), 2>, Unit>
  json_decode<Set<(UInt8, UInt8), 2>>(s)
end
export pure fn round_trip(a: UInt8) -> Result<Set<UInt8, 2>, Unit>
  let s: Set<UInt8, 2> = set_new()
  let t: Set<UInt8, 3> = s.add(a)
  json_decode<Set<UInt8, 2>>(match json_encode(t)
    Ok(v) -> v
    Err(_) -> "no"
  end)
end
`, []TargetKind{TargetEval, TargetPython, TargetJS}, cases) // Go and Erlang decline these types
}

func TestRegexReplaceOfEmptyMatchesAgrees(t *testing.T) {
	var cases []agreementCase
	for _, c := range [][3]string{
		{"star", "a", `"x"`}, {"star", "", `"x"`}, {"star", "baac", `"xbxcx"`}, {"star", "é", `"xéx"`}, {"star", "😀a😀", `"x😀x😀x"`},
		{"lazy", "aa", `"xaxax"`}, {"either", "ab", `"xaxbx"`}, {"groups", "aab", `"[aa][b][]"`}, {"word", "a b", `"xax xbx"`},
		{"plain", "aba", `"xbx"`},
	} {
		cases = append(cases, agreementCase{c[0], []eval.Value{eval.StringVal(c[1])}, c[2]})
	}
	var src strings.Builder
	for _, p := range [][3]string{{"star", "a*", "x"}, {"lazy", "a*?", "x"}, {"either", "|a", "x"}, {"groups", "(a*)(b*)", "[$1][$2][]"}, {"word", `\\b`, "x"}, {"plain", "a", "x"}} {
		src.WriteString("export pure fn " + p[0] + "(s: Utf8<0, 32>) -> Utf8<0, 512>\n  regex_replace(\"" + p[1] + "\", s, \"" + p[2] + "\", max_input_bytes: 64, max_steps: 1000)\nend\n")
	}
	checkAgreement(t, "\n"+src.String(), []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS}, cases) // Erlang declines regex
}

func TestFloatCastOverflowAgrees(t *testing.T) {
	f := func(x float64) eval.Value { return eval.Float64Val(x, ir.DefaultFloat64Policy()) }
	var cases []agreementCase
	for _, x := range []float64{1e300, -1e300, 9223372036854775808} {
		cases = append(cases, agreementCase{"to_int", []eval.Value{f(x)}, "F5-ARITH-OVERFLOW"},
			agreementCase{"to_small", []eval.Value{f(x)}, "F5-ARITH-OVERFLOW"}, agreementCase{"to_result", []eval.Value{f(x)}, `"ok":false`})
	}
	cases = append(cases,
		agreementCase{"to_uint", []eval.Value{f(-1)}, "F5-ARITH-OVERFLOW"}, agreementCase{"to_uint", []eval.Value{f(1e300)}, "F5-ARITH-OVERFLOW"},
		agreementCase{"to_small", []eval.Value{f(128)}, "F5-ARITH-OVERFLOW"}, agreementCase{"to_small", []eval.Value{f(-128)}, `"-128"`},
		agreementCase{"to_int", []eval.Value{f(-9223372036854775808)}, `"-9223372036854775808"`},
		agreementCase{"to_fixed", []eval.Value{f(1e300)}, "F5-ARITH-OVERFLOW"}, agreementCase{"to_fixed", []eval.Value{f(9007199254740992)}, "F5-ARITH-OVERFLOW"},
		agreementCase{"to_fixed", []eval.Value{f(1.5)}, `"150"`})
	checkAgreement(t, `
export pure fn to_int(a: Float64) -> Int64
  a as Int64
end
export pure fn to_small(a: Float64) -> Int8
  a as Int8
end
export pure fn to_uint(a: Float64) -> UInt64
  a as UInt64
end
export pure fn to_fixed(a: Float64) -> Fixed<2, 9, half_even>
  a as Fixed<2, 9, half_even>
end
export pure fn to_result(a: Float64) -> Result<Int64, Unit>
  a as Result<Int64, Unit>
end
`, []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS}, cases) // Erlang declines Float64
}

func TestFixedCastOverflowAgrees(t *testing.T) {
	f := func(raw int64) eval.Value { return eval.FixedVal(raw, 2, 18, ir.RoundHalfEven) }
	checkAgreement(t, `
export pure fn to_int(a: Fixed<2, 18, half_even>) -> Int8
  a as Int8
end
export pure fn to_uint(a: Fixed<2, 18, half_even>) -> UInt8
  a as UInt8
end
export pure fn to_wide(a: Fixed<2, 18, half_even>) -> UInt64
  a as UInt64
end
`, allTargets, []agreementCase{
		{"to_int", []eval.Value{f(12800)}, "F5-ARITH-OVERFLOW"}, {"to_int", []eval.Value{f(-12800)}, `"-128"`},
		{"to_uint", []eval.Value{f(-100)}, "F5-ARITH-OVERFLOW"}, {"to_uint", []eval.Value{f(25600)}, "F5-ARITH-OVERFLOW"},
		{"to_wide", []eval.Value{f(-100)}, "F5-ARITH-OVERFLOW"}, {"to_wide", []eval.Value{f(300)}, `"3"`},
	})
}

// A cast to an integer rounds the way the type being cast says to.
func TestCastToIntegerFollowsTheSourceRounding(t *testing.T) {
	inputs := []int64{-250, -190, -150, -50, -10, 10, 50, 150, 190, 250} // hundredths
	want := []struct {
		mode ir.RoundingMode
		ints string
	}{
		{ir.RoundHalfEven, "-2 -2 -2 0 0 0 0 2 2 2"},
		{ir.RoundHalfUp, "-3 -2 -2 -1 0 0 1 2 2 3"},
		{ir.RoundTrunc, "-2 -1 -1 0 0 0 0 1 1 2"},
		{ir.RoundFloor, "-3 -2 -2 -1 -1 0 0 1 1 2"},
		{ir.RoundCeil, "-2 -1 -1 0 0 1 1 2 2 3"},
	}
	var fixedSrc, floatSrc strings.Builder
	var fixedCases, floatCases []agreementCase
	for _, w := range want {
		m := string(w.mode)
		fixedSrc.WriteString(strings.ReplaceAll(`
export pure fn plain_MODE(a: Fixed<2, 9, MODE>) -> Int8
  a as Int8
end
export pure fn result_MODE(a: Fixed<2, 9, MODE>) -> Result<Int8, Unit>
  a as Result<Int8, Unit>
end
export pure fn unsigned_MODE(a: Fixed<2, 9, MODE>) -> UInt16
  a as UInt16
end
export pure fn sum_MODE(a: Fixed<2, 9, MODE>) -> Int8
  let zero: Fixed<2, 9, MODE> = fixed(0, 2)
  (a + zero) as Int8
end
export pure fn named_MODE(a: Fixed<2, 9, half_even>) -> Int8
  (a as Fixed<2, 9, MODE>) as Int8
end
export pure fn narrow_MODE(a: Fixed<2, 9, half_even>) -> Result<Fixed<0, 9, MODE>, Unit>
  a as Result<Fixed<0, 9, MODE>, Unit>
end
`, "MODE", m))
		floatSrc.WriteString(strings.ReplaceAll(`
export pure fn plain_MODE(a: Float64<reject, reject, MODE>) -> Int8
  a as Int8
end
export pure fn result_MODE(a: Float64<reject, reject, MODE>) -> Result<Int8, Unit>
  a as Result<Int8, Unit>
end
export pure fn unsigned_MODE(a: Float64<reject, reject, MODE>) -> UInt16
  a as UInt16
end
`, "MODE", m))
		policy := ir.DefaultFloat64Policy()
		policy.Rounding = w.mode
		for i, n := range strings.Fields(w.ints) {
			quoted, unsigned := `"`+n+`"`, `"`+n+`"`
			if strings.HasPrefix(n, "-") {
				unsigned = "F5-ARITH-OVERFLOW"
			}
			fixed := []eval.Value{eval.FixedVal(inputs[i], 2, 9, w.mode)}
			even := []eval.Value{eval.FixedVal(inputs[i], 2, 9, ir.RoundHalfEven)}
			float := []eval.Value{eval.Float64Val(float64(inputs[i])/100, policy)}
			fixedCases = append(fixedCases,
				agreementCase{"plain_" + m, fixed, quoted},
				agreementCase{"result_" + m, fixed, quoted},
				agreementCase{"unsigned_" + m, fixed, unsigned},
				agreementCase{"sum_" + m, fixed, quoted},
				agreementCase{"named_" + m, even, quoted},
				agreementCase{"narrow_" + m, even, quoted})
			floatCases = append(floatCases,
				agreementCase{"plain_" + m, float, quoted},
				agreementCase{"result_" + m, float, quoted},
				agreementCase{"unsigned_" + m, float, unsigned})
		}
	}
	t.Run("Fixed", func(t *testing.T) { checkAgreement(t, fixedSrc.String(), allTargets, fixedCases) })
	t.Run("Float64", func(t *testing.T) { checkAgreement(t, floatSrc.String(), allTargets[:4], floatCases) })
}

// Float64 without labels takes its rounding from the profile.
func TestCastToIntegerFollowsTheProfileRounding(t *testing.T) {
	prog := compileFor(t, "profile_rounding.fari", `fari 5
export application agreement

profile name "agreement" max_loop_steps 65536 max_alloc_bytes 1048576 max_call_depth 24 allow_float64 true float_rounding floor

export pure fn plain(a: Float64) -> Int8
  a as Int8
end
export pure fn literal() -> Int8
  -0.5 as Int8
end
`)
	policy := ir.DefaultFloat64Policy()
	policy.Rounding = ir.RoundFloor
	calls := []BatchCallCase{
		{Name: "plain", FnName: "plain", Args: []eval.Value{eval.Float64Val(-0.1, policy)}},
		{Name: "literal", FnName: "literal"},
	}
	for _, r := range requireAgreement(t, prog, calls, &RunOptions{Targets: allTargets[:4]}) {
		if got := r.Outcomes[0].ValueJSON; !strings.Contains(got, `"-1"`) {
			t.Errorf("%s: evaluator returned %s, want -1", r.Case.Name, got)
		}
	}
}

func TestFloatJSONTextAgrees(t *testing.T) {
	var cases []agreementCase
	for _, c := range []struct {
		x    float64
		text string
	}{
		{0, "0"}, {math.Copysign(0, -1), "-0"}, {1, "1"}, {-1.5, "-1.5"}, {999999.5, "999999.5"},
		{1e6, "1e+06"}, {-1234567.5, "-1.2345675e+06"}, {1e16, "1e+16"}, {123456789012345680, "1.2345678901234568e+17"}, {1e21, "1e+21"},
		{0.0001, "0.0001"}, {0.00001, "1e-05"}, {-1.05e-7, "-1.05e-07"}, {5e-324, "5e-324"}, {math.MaxFloat64, "1.7976931348623157e+308"},
	} {
		arg := []eval.Value{eval.Float64Val(c.x, ir.DefaultFloat64Policy())}
		cases = append(cases, agreementCase{"plain", arg, `"v":"` + c.text + `"`}, agreementCase{"nested", arg, `[` + c.text + `,1000000]`},
			agreementCase{"literal", arg, `[` + c.text + `,1000000]`})
	}
	checkAgreement(t, `
export pure fn plain(a: Float64) -> Result<Utf8<0, 64>, Unit>
  json_encode(a)
end
export pure fn nested(a: Float64) -> Result<Utf8<0, 64>, Unit>
  json_encode(Some((a, 1000000i32)))
end
export pure fn literal(a: Float64) -> Result<Utf8<0, 64>, Unit>
  json_encode(json_array[json_number(a), json_number(1000000i32)])
end
`, []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS}, cases)
}

// Go may fuse a product into the sum that follows it, which skips a rounding.
func TestFloatProductsRoundBeforeTheyAreAdded(t *testing.T) {
	f := func(x float64) eval.Value { return eval.Float64Val(x, ir.DefaultFloat64Policy()) }
	checkAgreement(t, `
export pure fn minus(x: Float64) -> Float64
  x * x - x * x
end
export pure fn plus(x: Float64, y: Float64) -> Float64
  let square: Float64 = x * x
  y + square
end
`, []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS}, []agreementCase{
		{"minus", []eval.Value{f(0.2)}, `"v":"0"`},
		{"minus", []eval.Value{f(1.1)}, `"v":"0"`},
		{"plus", []eval.Value{f(0.1), f(-0.010000000000000002)}, `"v":"0"`},
	})
}

func TestFixedAndFloatConvertExactly(t *testing.T) {
	var src strings.Builder
	var cases []agreementCase
	for _, m := range []struct{ mode, up, down string }{
		{"half_even", "2", "-2"}, {"half_up", "2", "-2"}, {"trunc", "2", "-2"}, {"floor", "2", "-3"}, {"ceil", "3", "-2"},
	} {
		src.WriteString(strings.ReplaceAll(`
export pure fn to_MODE(a: Float64) -> Fixed<1, 6, MODE>
  a as Fixed<1, 6, MODE>
end
`, "MODE", m.mode))
		// The nearest Float64 to 0.2 is slightly above it.
		cases = append(cases,
			agreementCase{"to_" + m.mode, []eval.Value{eval.Float64Val(0.2, ir.DefaultFloat64Policy())}, `"v":"` + m.up + `"`},
			agreementCase{"to_" + m.mode, []eval.Value{eval.Float64Val(-0.2, ir.DefaultFloat64Policy())}, `"v":"` + m.down + `"`})
	}
	src.WriteString(`
export pure fn back(a: Fixed<6, 18, half_even>) -> Float64
  a as Float64
end
`)
	for i := int64(0); i < 60; i++ {
		cases = append(cases, agreementCase{"back", []eval.Value{eval.FixedVal(999999999999999999-i*6567387534289, 6, 18, ir.RoundHalfEven)}, `"kind":"float"`})
	}
	checkAgreement(t, src.String(), []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS}, cases)
}
