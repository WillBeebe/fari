package harness

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// spin makes the first branch the last to finish, so a backend that goes by
// arrival gives a different answer. The harness builds a Go application, which
// race and quorum need, only for a program that declares an effect.
const orderSource = `fari 5
export application order_agreement

profile name "order_agreement" max_loop_steps 65536 max_alloc_bytes 131072 max_call_depth 24

effect unused
  kind external
  request Int64
  result Int64
  capability "order.unused"
  max_calls 1
  max_request_bytes 64
  max_result_bytes 64
  deadline 1s
  delivery at_most_once
  idempotent false
end

export fn spin(xs: Seq<Int64, 0, 64>, id: Int64, fail: Bool) -> Int64 ! {fail}
  let turns: Int64 = fold xs init 0i64 max_steps 64 |acc, x, i|
    let inner: Int64 = fold xs init 0i64 max_steps 64 |a, y, j|
      fold_continue(a + 1i64)
    end
    fold_continue(acc + inner)
  end
  let zero: Int64 = if fail then 0i64 else 1i64 end
  id / zero + turns - turns
end

export fn vote(xs: Seq<Int64, 0, 64>, f1: Bool, f2: Bool, f3: Bool) -> Result<Seq<Int64, 2, 3>, Utf8<1, 128>> ! {await, fail, clock}
  let none: Seq<Int64, 0, 64> = []
  quorum 2
    branch a -> spin(xs, 1i64, f1)
    branch b -> spin(none, 2i64, f2)
    branch c -> spin(none, 3i64, f3)
  end
end

export fn first(xs: Seq<Int64, 0, 64>, f1: Bool, f2: Bool, f3: Bool) -> Int64 ! {await, fail, clock}
  let none: Seq<Int64, 0, 64> = []
  race
    branch a -> spin(xs, 1i64, f1)
    branch b -> spin(none, 2i64, f2)
    branch c -> spin(none, 3i64, f3)
  end
end

export fn first_nested(xs: Seq<Int64, 0, 64>, f1: Bool, f2: Bool, f3: Bool) -> Int64 ! {await, fail, clock}
  let none: Seq<Int64, 0, 64> = []
  race
    branch a -> first(xs, f1, f2, f3) + 10i64
    branch b -> spin(none, 2i64, f2)
  end
end
`

func compileFor(t *testing.T, name, src string) *ir.Program {
	t.Helper()
	prog, _, _, err := CompileFariSource(name, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return prog
}

func requireAgreement(t *testing.T, prog *ir.Program, cases []BatchCallCase, opts *RunOptions) []BatchCaseResult {
	t.Helper()
	results, err := RunDifferentialBatch(prog, cases, opts)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if !r.Matched {
			t.Errorf("case %d %s: %s", i, r.Case.Name, r.Reason)
		}
	}
	return results
}

func TestRaceAndQuorumFollowDeclaredOrder(t *testing.T) {
	prog := compileFor(t, "order.fari", orderSource)
	elems := make([]eval.Value, 64)
	for i := range elems {
		elems[i] = eval.Int64Val(int64(i))
	}
	var cases []BatchCallCase
	for range 10 {
		for _, fn := range []string{"vote", "first", "first_nested"} {
			for mask := range 8 {
				cases = append(cases, BatchCallCase{
					Name: fmt.Sprintf("%s/failing=%03b", fn, mask), FnName: fn,
					Args: []eval.Value{eval.SeqVal(64, elems...), eval.BoolVal(mask&1 != 0), eval.BoolVal(mask&2 != 0), eval.BoolVal(mask&4 != 0)},
				})
			}
		}
	}
	results := requireAgreement(t, prog, cases, &RunOptions{Targets: []TargetKind{TargetEval, TargetGo, TargetOTP}})
	// The reference itself must take declared order and name the failure.
	for i, want := range map[int]string{0: `{"kind":"int","v":"1"},{"kind":"int","v":"2"}`, 7: "E-QUORUM-FAILED: quorum K=2/3 failed\"", 8: `{"kind":"int","v":"1"}`} {
		if got := results[i].Outcomes[0].ValueJSON; !strings.Contains(got, want) {
			t.Errorf("%s: evaluator returned %s, want it to contain %s", results[i].Case.Name, got, want)
		}
	}
}

func TestJSONDecodeRefusesUnpairedSurrogates(t *testing.T) {
	prog := compileFor(t, "surrogate.fari", `fari 5
export application surrogate_agreement

profile name "surrogate_agreement" max_loop_steps 64 max_alloc_bytes 65536 max_call_depth 16

export fn decode(raw: Utf8<0, 256>) -> Result<Seq<Utf8<0, 64>, 0, 8>, Unit>
  json_decode<Seq<Utf8<0, 64>, 0, 8>>(raw)
end
`)
	accepted := []string{`["\ud83d\ude00"]`, `["\uD83D\uDE00x"]`, `["\\ud800"]`, `["\\\\ud800"]`, `["\ud7ff\ue000"]`, `["😀"]`}
	refused := []string{`["a\ud800b"]`, `["\ud800"]`, `["\udc00"]`, `["\ud800\ud800"]`, `["\ud800\u0041"]`, `["\ud800\\udc00"]`, `["\\\ud800"]`,
		`["\ude00\ud83d"]`, `["\ud83d\ude00\ude00"]`, `["\uDFFF"]`, `["\ud800`, `["\ud8"]`}
	var cases []BatchCallCase
	for _, raw := range append(slices.Clone(accepted), refused...) {
		cases = append(cases, BatchCallCase{Name: raw, FnName: "decode", Args: []eval.Value{eval.StringVal(raw)}})
	}
	results := requireAgreement(t, prog, cases, &RunOptions{Targets: []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetOTP}})
	for i, r := range results {
		if ok := strings.Contains(r.Outcomes[0].ValueJSON, `"ok":true`); ok != (i < len(accepted)) {
			t.Errorf("%s: evaluator returned %s", r.Case.Name, r.Outcomes[0].ValueJSON)
		}
	}
}

func TestTicketNeedsHostCapability(t *testing.T) {
	prog := compileFor(t, "ticket.fari", `fari 5
export application ticket_agreement

profile name "ticket_agreement" max_loop_steps 64 max_alloc_bytes 65536 max_call_depth 16 max_pending_tickets 4

effect fetch
  kind external
  request Int64
  result Int64
  capability "ticket.fetch"
  max_calls 4
  max_request_bytes 64
  max_result_bytes 64
  deadline 1s
  delivery at_most_once
  idempotent false
end

export fn ask(n: Int64) -> (Int64, Ticket<fetch, Int64>) ! {await, external, fetch}
  let tk: Ticket<fetch, Int64> = perform fetch(n)
  (n, tk)
end
`)
	cases := []BatchCallCase{{Name: "ask", FnName: "ask", Args: []eval.Value{eval.Int64Val(7)}}}
	for _, tc := range []struct {
		granted map[string]bool
		want    OutcomeStatus
	}{
		{nil, OutcomeTrap},
		{map[string]bool{"ticket.other": true}, OutcomeTrap},
		{map[string]bool{"ticket.fetch": false}, OutcomeTrap},
		{map[string]bool{"ticket.fetch": true}, OutcomeOK},
	} {
		t.Run(fmt.Sprint(tc.granted), func(t *testing.T) {
			results := requireAgreement(t, prog, cases, &RunOptions{
				Targets: []TargetKind{TargetEval, TargetGo, TargetOTP}, Capabilities: tc.granted,
			})
			for _, out := range results[0].Outcomes {
				if out.Status != tc.want {
					t.Errorf("%s: got %s (%s), want %s", out.Target, out.Status, out.Error, tc.want)
				}
			}
		})
	}
}

func TestChoiceAsJSONStringAgrees(t *testing.T) {
	prog := compileFor(t, "named.fari", `fari 5
export application named_agreement

profile name "named_agreement" max_loop_steps 64 max_alloc_bytes 65536 max_call_depth 16

export choice Verdict json "string"
  keep
  nil_only
  True
end

export record Reply json "closed"
  strategy: Verdict
  other: Option<Verdict> omit_if_missing
end

export fn decode(raw: Utf8<0, 256>) -> Result<Reply, Unit>
  json_decode<Reply, Unit>(raw)
end

export fn encode(v: Reply) -> Result<Utf8<0, 256>, Unit>
  json_encode(v)
end

export fn round_trip(raw: Utf8<0, 256>) -> Result<Utf8<0, 256>, Unit>
  let v: Reply = json_decode<Reply, Unit>(raw)?
  json_encode(v)
end
`)
	accepted := []string{`{"strategy":"keep"}`, `{"strategy":"nil_only","other":"True"}`, `{"strategy":"\u006beep","other":null}`}
	refused := []string{`{"strategy":"Keep"}`, `{"strategy":""}`, `{"strategy":"true"}`, `{"strategy":true}`, `{"strategy":null}`,
		`{"strategy":{"variant":"keep"}}`, `{"strategy":["keep"]}`, `{"strategy":0}`, `{}`, `{"strategy":"keep","other":"no"}`,
		`{"strategy":"keep","extra":0}`, `{"strategy":"keep","Strategy":"keep"}`}
	var cases []BatchCallCase
	for _, fn := range []string{"decode", "round_trip"} {
		for _, raw := range append(slices.Clone(accepted), refused...) {
			cases = append(cases, BatchCallCase{Name: fn + " " + raw, FnName: fn, Args: []eval.Value{eval.StringVal(raw)}})
		}
	}
	results := requireAgreement(t, prog, cases, &RunOptions{Targets: []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetOTP}})
	for i, r := range results {
		if ok := strings.Contains(r.Outcomes[0].ValueJSON, `"ok":true`); ok != (i%(len(accepted)+len(refused)) < len(accepted)) {
			t.Errorf("%s: evaluator returned %s", r.Case.Name, r.Outcomes[0].ValueJSON)
		}
	}
	if got := results[len(accepted)+len(refused)+1].Outcomes[0].ValueJSON; !strings.Contains(got, `{\"other\":\"True\",\"strategy\":\"nil_only\"}`) {
		t.Errorf("round trip returned %s", got)
	}
}
