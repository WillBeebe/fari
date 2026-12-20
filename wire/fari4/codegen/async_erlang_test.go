package codegen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// A second, unrelated actor ensures both the transition and inbound validation
// are derived from the module. Read must return the last successfully stored ID.
const otpTestSource = `fari 4
choice Command derives Data, Eq
    Store
    Read
end
record State
    id : UInt
end
record Label
    key : Ascii<1,3>
    text : Utf8<1,2>
end
type Index = Range<0,10>
type Action = Command
type Switch = Bool
type Tag = Label
record Event
    id : Index
    action : Action
    enabled : Switch
    label : Tag
end
record Reply
    id : UInt
end
record Step
    state : State
    reply : Reply
end

export refrain initial(epoch: UInt) -> State ! {}
    return State { id: epoch }
end
export decision next_turn(s: State, e: Event) -> Step ! {}
    if not e.enabled or len(e.label.text) <= 1
        return Step { state: s, reply: Reply { id: 0 } }
    end
    let next = match e.action | e.label.text | e.id
        Store | "\u00e9" | 010 -> initial(e.id)
        _     | _        | _   -> s
    end
    return Step { state: next, reply: Reply { id: next.id } }
end
`

func TestAsyncErlangEmission(t *testing.T) {
	mod := checkTestModule(t, otpTestSource, spec.TargetGoLibrary)
	emit := func() []byte {
		t.Helper()
		gen, d := EmitAsyncErlang(mod, "sample")
		if d != nil {
			t.Fatal(d)
		}
		return gen
	}
	src := emit()
	if !bytes.Equal(src, emit()) || !bytes.Contains(src, fmt.Appendf(nil, "%x", sha256.Sum256([]byte(otpTestSource)))) {
		t.Fatal("emission must be deterministic and carry the source digest")
	}
	for _, name := range []string{"Bad", "", "fn'", "a.b", strings.Repeat("a", 256)} {
		if _, d := EmitAsyncErlang(mod, name); d == nil || d.Code != spec.ErrTarget {
			t.Fatalf("accepted invalid module %q", name)
		}
	}
	mod.Refrains[0].Body = &spec.IRPrim{Op: "unknown"}
	if _, d := EmitAsyncErlang(mod, "sample"); d == nil || d.Code != spec.ErrTarget {
		t.Fatal("accepted unsupported IR")
	}
	rangePattern := strings.Replace(otpTestSource, "010 ->", "9..10 ->", 1)
	mod = checkTestModule(t, rangePattern, spec.TargetGoLibrary)
	if _, d := EmitAsyncErlang(mod, "sample"); d == nil || d.Code != spec.ErrTarget {
		t.Fatal("accepted unsupported range pattern")
	}
}

func TestAsyncErlangNative(t *testing.T) {
	for _, name := range []string{"erlc", "erl"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is required for native OTP testing", name)
		}
	}
	mod := checkTestModule(t, otpTestSource, spec.TargetGoLibrary)
	src, d := EmitAsyncErlang(mod, "sample")
	if d != nil {
		t.Fatal(d)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample.erl"), src, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s\n%s", name, err, out, src)
		}
	}
	run("erlc", "-Werror", "sample.erl")
	run("erl", "+S", "2", "-noshell", "-eval", `
        {error,invalid_epoch} = sample:start_link(-1),
        {error,invalid_epoch} = sample:start_link(1 bsl 64),
        Max = (1 bsl 64)-1,
        {ok,P} = sample:start_link(Max),
        Label = #{key => <<"abc">>, text => <<195,169>>},
        E = #{id => 10, action => 'Store', enabled => true, label => Label},
        Send = fun(Event) -> sample:send_request(P, Event) end,
        Await = fun(Ticket) -> gen_server:wait_response(Ticket, 3000) end,
        Bad = [none, maps:remove(label,E), E#{extra => true},
               E#{id := 11}, E#{id := -1}, E#{id := 0.5},
               E#{action := 'Other'}, E#{enabled := 0},
               E#{label := Label#{key := <<"abcd">>}},
               E#{label := Label#{key := <<31>>}},
               E#{label := Label#{text := <<255>>}},
               E#{label := Label#{text := <<195>>}},
               E#{label := Label#{text := <<195,169,48>>}}],
        [{reply,{error,invalid_event}} = Await(Send(B)) || B <- Bad],
        Read = E#{action := 'Read'},
        Short = E#{label := Label#{text := <<"x">>}},
        [A,B,C,D,H] = [Send(R) || R <- [E#{id := 8},E,E#{id := 4,enabled := false},Read,Short]],
        {reply,{ok,#{id := 0}}} = Await(H),
        {reply,{ok,#{id := 10}}} = Await(D),
        {reply,{ok,#{id := 0}}} = Await(C),
        {reply,{ok,#{id := 10}}} = Await(B),
        {reply,{ok,#{id := Max}}} = Await(A),
        ok = sample:stop(P),
        halt().`)
}
