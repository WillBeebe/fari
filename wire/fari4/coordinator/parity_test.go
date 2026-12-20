package coordinator

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4"
	p "github.com/WillBeebe/fari/wire/fari4/coordinator/internal/coordpolicy"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Expected decisions and effects are specified independently of all three
// runtimes. Also compare every continuation, ticket, permit and receipt.
func scenarios(t *testing.T) []Trace {
	t.Helper()
	var all []Trace
	var tr Trace
	start := startEvent()
	a, b := start.Binding, start.Other
	turn := func(e Event, d Decision, left, right Effect) State {
		t.Helper()
		var prev State
		if n := len(tr.Replies); n > 0 {
			prev = tr.Replies[n-1].Snapshot()
		}
		r, err := tr.advance(e)
		if err != nil || r.Decision() != d || r.LeftEffect() != left || r.RightEffect() != right {
			t.Fatalf("trace %d event %d (%+v): got %+v %v, want decision/effects %d/%d/%d", len(all), len(tr.Events), e, r, err, d, left, right)
		}
		if d != Applied && d != Expired && r.Snapshot() != prev {
			t.Fatal("rejected event mutated state")
		}
		return r.Snapshot()
	}
	zero := Binding{}
	plain := func(e Event, d Decision) State { t.Helper(); return turn(e, d, NoEffect, NoEffect) }
	event := func(sig Signal, x Binding, seq uint64) Event {
		return Event{Signal: sig, Call: start.Call, Binding: x, Seq: seq, At: 1}
	}
	accept := func(x Binding) Event {
		e := event(Accepted, x, 1)
		e.RequestReceipt = x.Peer
		return e
	}
	verified := func(x Binding, value Payload) Event {
		e := event(Response, x, 2)
		e.RequestReceipt, e.ResponseReceipt, e.Verified, e.Value = x.Peer, x.Peer+100, true, value
		return e
	}
	begin := func(join Join, op Operation) {
		t.Helper()
		start.Call.Join, start.Call.Operation = join, op
		tr = Trace{Epoch: start.Call.Epoch}
		s := turn(start, Applied, Submit, Submit)
		if s.Left().Phase() != Offered || s.Right().Phase() != Offered {
			t.Fatal("fan-out did not reserve both slots")
		}
	}
	finish := func(o Outcome) {
		t.Helper()
		checkFinished(t, tr, o)
		all = append(all, tr)
	}
	for _, first := range []Binding{a, b} {
		begin(FirstVerified, StatusOf)
		plain(start, Capacity)
		if s := plain(accept(a), Applied); s.Left().Phase() != Live {
			t.Fatal("request not admitted")
		}
		plain(accept(a), BadSequence)
		plain(accept(b), Applied)
		bad := verified(first, Ready)
		bad.Verified = false
		plain(bad, Unverified)
		bad = verified(first, Ready)
		bad.RequestReceipt++
		plain(bad, Unverified)
		bad = verified(first, Ready)
		bad.ResponseReceipt = 0
		plain(bad, Unverified)
		plain(verified(first, Yes), WrongAnswer)
		plain(verified(first, Blocked), WrongAnswer)
		for _, modify := range []func(*Event){
			func(e *Event) { e.Binding.Peer++ },
			func(e *Event) { e.Binding.Channel++ },
			func(e *Event) { e.Binding.Attempt++ },
			func(e *Event) { e.Binding.Permit++ },
			func(e *Event) { e.Call.Epoch++ },
			func(e *Event) { e.Call.Invocation++ },
			func(e *Event) { e.Call.TaskID[15]++ },
			func(e *Event) { e.At = 0 },
		} {
			stale := verified(first, Ready)
			modify(&stale)
			plain(stale, Stale)
		}
		other, outcome, l, r := b, LeftWon, NoEffect, CancelAndDrain
		if first == b {
			other, outcome, l, r = a, RightWon, CancelAndDrain, NoEffect
		}
		turn(verified(first, Empty), Applied, l, r)
		plain(verified(first, Empty), Closed)
		plain(verified(other, Ready), Closed)
		plain(event(Drained, other, 2), Applied)
		plain(event(Drained, other, 2), Closed)
		w, ok := tr.Winner()
		if !ok || bindingOf(w) != first || w.RequestReceipt() != first.Peer || w.ResponseReceipt() != first.Peer+100 || w.Answer().Value() != Empty {
			t.Fatal("lost winner")
		}
		finish(outcome)
	}
	begin(FirstVerified, StatusOf)
	s := turn(event(Refused, a, 1), Applied, RestorePermit, NoEffect)
	if !s.Left().Unspent() {
		t.Fatal("permit was not restored")
	}
	s = turn(event(Uncertain, b, 1), Applied, NoEffect, RetireAttempt)
	if s.Right().Unspent() {
		t.Fatal("uncertain attempt restored authority")
	}
	plain(event(Timeout, b, 2), Invalid)
	plain(event(Fault, a, 2), Invalid)
	retry := event(Retry, a, 2)
	retry.Other = a
	plain(retry, Stale)
	retry.Other.Attempt++
	turn(retry, Applied, Submit, NoEffect)
	plain(accept(a), Stale)
	turn(event(Refused, retry.Other, 1), Applied, RestorePermit, NoEffect)
	retry = event(Retry, b, 2)
	retry.Other = b
	retry.Other.Attempt++
	plain(retry, NoAuthority)
	retry.Other.Permit++
	turn(retry, Applied, NoEffect, Submit)
	plain(event(Retry, retry.Other, 1), RetryLimit)
	turn(event(Uncertain, retry.Other, 1), Applied, NoEffect, RetireAttempt)
	finish(NoWinner)

	for _, answer := range []Payload{Yes, No} {
		begin(AllAgree, IsReady)
		plain(accept(a), Applied)
		plain(accept(b), Applied)
		plain(verified(b, Ready), WrongAnswer)
		plain(verified(b, Yes), Applied)
		plain(verified(b, Yes), Closed)
		plain(verified(a, answer), Applied)
		if answer == Yes {
			finish(Agreement)
		} else {
			finish(Disagreement)
		}
	}

	begin(FirstVerified, StatusOf)
	plain(accept(a), Applied)
	plain(event(Timeout, a, 2), Applied)
	plain(verified(a, Ready), Closed)
	plain(event(Fault, b, 1), Applied)
	finish(NoWinner)

	begin(FirstVerified, StatusOf)
	plain(accept(a), Applied)
	turn(event(Replaced, a, 2), Applied, CancelAndDrain, CancelAndDrain)
	plain(event(Drained, a, 2), Applied)
	plain(event(Drained, b, 1), Applied)
	finish(ChannelChanged)

	begin(FirstVerified, StatusOf)
	plain(accept(a), Applied)
	late := verified(a, Ready)
	late.At = start.Call.WorkBy
	turn(late, Expired, CancelAndDrain, CancelAndDrain)
	tick := event(Tick, zero, 0)
	tick.At = start.Call.DrainBy
	turn(tick, Expired, ForceRetire, ForceRetire)
	finish(Deadline)

	// Admission reports can race a winner, parent cancellation or expiry.
	// Reconcile each permit once without reopening the closed group.
	begin(FirstVerified, StatusOf)
	plain(accept(a), Applied)
	turn(verified(a, Empty), Applied, NoEffect, CancelAndDrain)
	s = turn(event(Refused, b, 1), Applied, NoEffect, RestorePermit)
	if !s.Right().Unspent() {
		t.Fatal("pre-send refusal lost the permit during drain")
	}
	plain(event(Refused, b, 1), Closed)
	finish(LeftWon)

	begin(FirstVerified, StatusOf)
	turn(event(Cancel, zero, 0), Applied, CancelAndDrain, CancelAndDrain)
	s = plain(accept(a), Applied)
	if s.Left().Phase() != Draining || s.Left().Seq() != 2 || s.Left().RequestReceipt() != a.Peer {
		t.Fatal("late acknowledgement lost the request receipt")
	}
	s = turn(event(Uncertain, b, 1), Applied, NoEffect, RetireAttempt)
	if s.Right().Unspent() {
		t.Fatal("uncertain attempt restored authority during drain")
	}
	plain(event(Drained, a, 2), Applied)
	finish(Cancelled)

	begin(FirstVerified, StatusOf)
	refused := event(Refused, a, 1)
	refused.At = start.Call.WorkBy
	turn(refused, Expired, RestorePermit, CancelAndDrain)
	plain(refused, BadSequence)
	drain := event(Drained, b, 1)
	drain.At = refused.At
	plain(drain, Applied)
	finish(Deadline)

	// An acknowledgement observed at or beyond the hard deadline cannot
	// recover an expired permit or replace the original cancellation cause.
	for _, cancelled := range []bool{false, true} {
		begin(FirstVerified, StatusOf)
		result := Deadline
		if cancelled {
			turn(event(Cancel, zero, 0), Applied, CancelAndDrain, CancelAndDrain)
			result = Cancelled
		}
		refused.At = start.Call.DrainBy
		s = turn(refused, Expired, ForceRetire, ForceRetire)
		if s.Left().Unspent() {
			t.Fatal("reissued permit after hard retirement")
		}
		plain(refused, Closed)
		finish(result)
	}

	begin(FirstVerified, StatusOf)
	old := accept(a)
	turn(event(Restart, zero, 0), Applied, CancelAndDrain, CancelAndDrain)
	plain(start, Capacity)
	plain(event(Drained, a, 1), Applied)
	plain(event(Drained, b, 1), Applied)
	checkFinished(t, tr, Restarted)
	plain(start, Stale)
	start.Call.Epoch++
	turn(start, Applied, Submit, Submit)
	plain(old, Stale)
	turn(event(Cancel, zero, 0), Applied, CancelAndDrain, CancelAndDrain)
	plain(event(Drained, b, 1), Applied)
	plain(event(Drained, a, 1), Applied)
	finish(Cancelled)

	// Also replay a genuine live race, including the observed winner and
	// any in-flight acknowledgements. The scheduler chooses the order.
	start = startEvent()
	live, err := Run(t.Context(), start, func(_ context.Context, c Call, b Binding) Submission {
		return Submission{Signal: Accepted, RequestReceipt: b.Peer, Await: func(context.Context) Delivery {
			return Delivery{Call: c, Binding: b, Signal: Response, Verified: true,
				RequestReceipt: b.Peer, ResponseReceipt: b.Peer + 100, Value: Empty}
		}}
	})
	if err != nil {
		t.Fatal(err)
	}
	w, ok := live.Winner()
	if !ok || w.RequestReceipt() != w.Binding().Peer() || w.ResponseReceipt() != w.Binding().Peer()+100 {
		t.Fatal("live race lost its sender or receipt")
	}
	if bindingOf(w) == start.Binding {
		checkFinished(t, live, LeftWon)
	} else {
		checkFinished(t, live, RightWon)
	}
	return append(all, live)
}

// Decode the public generated record accessors using the checked schema.
// A new field or choice is automatically included in the parity comparison.
func asValue(t *testing.T, m *spec.ModuleIR, v reflect.Value) interp.Value {
	t.Helper()
	switch v.Kind() {
	case reflect.Bool:
		return interp.BoolVal(v.Bool())
	case reflect.Uint64:
		return interp.UintVal(v.Uint())
	case reflect.String:
		return interp.StringVal(v.String())
	case reflect.Uint32:
		for _, c := range m.Choices {
			if c.ID.Name == v.Type().Name() && v.Uint() > 0 && v.Uint() <= uint64(len(c.Variants)) {
				tag := c.Variants[v.Uint()-1]
				return interp.CtorVal(c.ID, tag.Name, tag.Tag)
			}
		}
	case reflect.Struct:
		for _, r := range m.Records {
			if r.ID.Name != v.Type().Name() {
				continue
			}
			fields := map[string]interp.Value{}
			for _, f := range r.Fields {
				name := ""
				for _, part := range strings.Split(f.Name, "_") {
					name += strings.ToUpper(part[:1]) + part[1:]
				}
				fields[f.Name] = asValue(t, m, v.MethodByName(name).Call(nil)[0])
			}
			return interp.RecordVal(fields)
		}
	}
	t.Fatalf("unmapped %v", v.Type())
	return interp.Value{}
}

func term(v interp.Value) string {
	switch v.Kind {
	case interp.ValUint:
		return strconv.FormatUint(v.Uint, 10)
	case interp.ValBool:
		return strconv.FormatBool(v.Bool)
	case interp.ValString:
		return "<<" + strconv.Quote(v.Str) + ">>"
	case interp.ValCtor:
		return "'" + v.Variant + "'"
	case interp.ValRecord:
		var fields []string
		for name, field := range v.Fields {
			fields = append(fields, "'"+name+"' => "+term(field))
		}
		sort.Strings(fields)
		return "#{" + strings.Join(fields, ",") + "}"
	}
	panic("unexpected fixture type")
}

func TestAsyncCoordinatorParity(t *testing.T) {
	const path = "internal/coordpolicy/actor.fari"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := fari4.CheckWithProfile(src, path, spec.DefaultProfile())
	if err != nil {
		t.Fatal(err)
	}
	goSrc, err := fari4.CompileAsyncGo(src, "coordpolicy")
	if err != nil {
		t.Fatal(err)
	}
	if checkedIn, err := os.ReadFile("internal/coordpolicy/policy_gen.go"); err != nil || !bytes.Equal(checkedIn, goSrc) {
		t.Fatalf("regenerate coordpolicy: %v", err)
	}
	eval := func(fn string, args ...interp.Value) interp.Value {
		t.Helper()
		r, err := interp.Eval(m, fn, args, interp.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		return r.Value
	}
	type result struct {
		reply Reply
		err   error
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var fixture strings.Builder
	for i, tr := range scenarios(t) {
		in, out := p.OpenActor(ctx, tr.Epoch, func(r Reply, err error) result { return result{r, err} })
		if cap(in) != 2 {
			t.Fatal("unbounded mailbox")
		}
		s := eval("initial", interp.UintVal(tr.Epoch))
		var turns []string
		for j, e := range tr.Events {
			input, err := e.lower()
			if err != nil {
				t.Fatal(err)
			}
			in <- input
			got, ok := <-out
			if !ok || got.err != nil || got.reply != tr.Replies[j] {
				t.Fatalf("Go mailbox trace %d turn %d: %+v", i, j, got)
			}
			iv := asValue(t, m, reflect.ValueOf(input))
			step := eval("next_turn", s, iv)
			s = step.Fields["state"]
			expected := asValue(t, m, reflect.ValueOf(got.reply))
			if !step.Fields["reply"].Equal(expected) || !s.Equal(expected.Fields["snapshot"]) {
				t.Fatalf("interpreter trace %d turn %d: got %v, want %v", i, j, step, expected)
			}
			turns = append(turns, "{"+term(iv)+","+term(expected)+"}")
		}
		close(in)
		if _, ok := <-out; ok || ctx.Err() != nil {
			t.Fatal("Go mailbox failed to drain")
		}
		fmt.Fprintf(&fixture, "{%d,[%s]}.\n", tr.Epoch, strings.Join(turns, ",\n"))
	}
	erlSrc, err := fari4.CompileAsyncErlang(src, "coord")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("OTP", func(t *testing.T) {
		dir := t.TempDir()
		for name, data := range map[string][]byte{"coord.erl": erlSrc, "cases.term": []byte(fixture.String())} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		run := func(name string, args ...string) {
			t.Helper()
			if _, err := exec.LookPath(name); err != nil && os.Getenv("FARI_REQUIRE_OTP") != "1" {
				t.Skipf("requires %s", name)
			}
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", name, err, out)
			}
		}
		otp, err := filepath.Abs("otp")
		if err != nil {
			t.Fatal(err)
		}
		run("erlc", "-Werror", "coord.erl", filepath.Join(otp, "fari_coordinator.erl"), filepath.Join(otp, "fari_coordinator_test.erl"))
		run("erl", "+S", "2:2", "-noshell", "-eval", `
{ok, Traces} = file:consult("cases.term"),
lists:foreach(fun({Epoch, Turns}) ->
    {ok, Pid} = coord:start_link(Epoch, 2),
    lists:foreach(fun({Event, Expected}) ->
        T = coord:send_request(Pid, Event),
        {reply, {ok, Expected}} = gen_server:wait_response(T, 2000),
        #{snapshot := State} = Expected,
        State = sys:get_state(Pid)
    end, Turns),
    ok = coord:stop(Pid)
end, Traces),
[{_, [{Start, _} | _]} | _] = Traces,
ok = fari_coordinator_test:run(Start),
halt().`)
	})
}
