package codegen

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Keep lexical and declaration order opposite. The two guards both rely on
// short-circuiting to establish the divisor's lower bound.
const asyncSemanticsSource = `fari 4
choice Mode derives Data, Ord
    Zulu
    Alpha
end
record State
    epoch : UInt
end
record Event
    n : UInt
    left : Mode
    right : Mode
    duration : Quantity<ms,0,1000>
    text : Utf8<0,8>
end
record Reply
    guarded_and : Bool
    guarded_or : Bool
    before : Bool
    after : Bool
    coherent : Bool
    scaled : Bool
    lexical : Bool
end
record Step
    state : State
    reply : Reply
end
export refrain initial(epoch: UInt) -> State ! {}
    return State { epoch: epoch }
end
export decision next_turn(s: State, e: Event) -> Step ! {}
    let n = e.n
    let a = e.left == Alpha
    let b = e.right == Alpha
    let before = e.left < e.right
    let after = e.left > e.right
    let coherent = (before == (a < b)) and (after == (a > b)) and ((e.left <= e.right) == (a <= b)) and ((e.left >= e.right) == (a >= b))
    let scaled = match e.duration
        1s -> true
        _  -> false
    end
    return Step { state: s, reply: Reply {
        guarded_and: n > 0 and (s.epoch / n > 1),
        guarded_or: n <= 0 or (s.epoch / n > 1),
        before: before, after: after, coherent: coherent,
        scaled: scaled, lexical: e.text < "m"
    } }
end
`

func TestAsyncShortCircuitAndOrdering(t *testing.T) {
	mod := checkTestModule(t, asyncSemanticsSource, spec.TargetGoLibrary)
	modes := map[string]interp.Value{}
	for _, v := range mod.Choices[0].Variants {
		modes[v.Name] = interp.CtorVal(mod.Choices[0].ID, v.Name, v.Tag)
	}
	initial, err := interp.Eval(mod, "initial", []interp.Value{interp.UintVal(6)}, interp.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var goCalls, otpCalls strings.Builder
	keys := []string{"guarded_and", "guarded_or", "before", "after", "coherent", "scaled", "lexical"}
	for i, tc := range []struct {
		n           uint64
		left, right string
		ms          uint64
		text        string
		want        [7]bool
	}{
		{0, "Zulu", "Alpha", 1, "a", [7]bool{false, true, true, false, true, false, true}},
		{2, "Alpha", "Zulu", 1000, "z", [7]bool{true, true, false, true, true, true, false}},
		{6, "Zulu", "Zulu", 0, "m", [7]bool{false, false, false, false, true, false, false}},
		{7, "Alpha", "Alpha", 999, "", [7]bool{false, false, false, false, true, false, true}},
	} {
		event := interp.RecordVal(map[string]interp.Value{
			"n": interp.UintVal(tc.n), "left": modes[tc.left], "right": modes[tc.right],
			"duration": interp.QuantityVal(tc.ms, spec.DimBase(spec.DimBaseMS)), "text": interp.StringVal(tc.text),
		})
		step, err := interp.Eval(mod, "next_turn", []interp.Value{initial.Value, event}, interp.DefaultConfig())
		if err != nil {
			t.Fatalf("interpreter turn %d: %v", i, err)
		}
		reply := step.Value.Fields["reply"]
		var fields []string
		for j, key := range keys {
			if got := reply.Fields[key]; !got.Equal(interp.BoolVal(tc.want[j])) {
				t.Errorf("interpreter turn %d %s got %v, want %t", i, key, got, tc.want[j])
			}
			fields = append(fields, fmt.Sprintf("%s := %t", otpAtom(key), tc.want[j]))
		}
		fmt.Fprintf(&goCalls, "check(%d, Mode%s, Mode%s, %d, %q, %#v)\n",
			tc.n, tc.left, tc.right, tc.ms, tc.text, tc.want)
		fmt.Fprintf(&otpCalls, "{reply,{ok,#{%s}}} = Send(#{n=>%d,left=>'%s',right=>'%s',duration=>%d,text=><<%q>>}),\n",
			strings.Join(fields, ", "), tc.n, tc.left, tc.right, tc.ms, tc.text)
	}

	goSrc, d := EmitAsyncGo(mod, "sample")
	if d != nil {
		t.Fatal(d)
	}
	runGeneratedLibTest(t, "sample", goSrc, `package sample
import ("context"; "testing"; "time")
func TestTurns(t *testing.T) {
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    type result struct{ r Reply; err error }
    in, out := OpenActor(ctx, 6, func(r Reply, err error) result { return result{r,err} })
    defer close(in)
    check := func(n uint64, l,r Mode, ms uint64, text string, want [7]bool) {
        t.Helper()
        e, err := NewEvent(n,l,r,ms,text)
        if err != nil { t.Fatal(err) }
        in <- e
        v, ok := <-out
        if !ok || v.err != nil { t.Fatalf("turn failed: %+v",v) }
        q := v.r
        got := [7]bool{q.GuardedAnd(),q.GuardedOr(),q.Before(),q.After(),q.Coherent(),q.Scaled(),q.Lexical()}
        if got != want { t.Fatalf("got %v, want %v",got,want) }
    }
`+goCalls.String()+"}")
	erlSrc, d := EmitAsyncErlang(mod, "sample")
	if d != nil {
		t.Fatal(d)
	}
	t.Run("OTP", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "sample.erl"), erlSrc, 0600); err != nil {
			t.Fatal(err)
		}
		run := func(tool string, args ...string) {
			t.Helper()
			if _, err := exec.LookPath(tool); err != nil && os.Getenv("FARI_REQUIRE_OTP") != "1" {
				t.Skipf("requires %s", tool)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, tool, args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", tool, err, out)
			}
		}
		run("erlc", "-Werror", "sample.erl")
		run("erl", "+S", "2:2", "-noshell", "-eval", `
{ok,P} = sample:start_link(6),
Send = fun(E) -> gen_server:wait_response(sample:send_request(P,E),5000) end,
`+otpCalls.String()+"ok = sample:stop(P), halt().")
	})
}

func TestAsyncRejectsRecordOrdering(t *testing.T) {
	src := strings.Replace(asyncSemanticsSource, "record State", "record State derives Data, Ord", 1)
	src = strings.Replace(src, `e.text < "m"`, "s < s", 1)
	mod := checkTestModule(t, src, spec.TargetGoLibrary)
	for _, emit := range []func(*spec.ModuleIR, string) ([]byte, *spec.Diag){EmitAsyncGo, EmitAsyncErlang} {
		if _, d := emit(mod, "sample"); d == nil || d.Code != spec.ErrTarget {
			t.Fatalf("expected target rejection for ordered records, got %v", d)
		}
	}
}
