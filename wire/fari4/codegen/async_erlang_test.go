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

func TestAsyncOTPSupervisionAndElixir(t *testing.T) {
	for _, tool := range []string{"erlc", "erl", "elixir"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("FARI_REQUIRE_ELIXIR") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s", tool)
		}
	}
	m := checkTestModule(t, otpTestSource, spec.TargetGoLibrary)
	dir := t.TempDir()
	for ext, emit := range map[string]func(*spec.ModuleIR, string) ([]byte, *spec.Diag){"erl": EmitAsyncErlang, "ex": EmitAsyncElixir} {
		src, d := emit(m, "sample")
		if d != nil {
			t.Fatal(d)
		}
		if err := os.WriteFile(filepath.Join(dir, "sample."+ext), src, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(cmd string, args ...string) {
		t.Helper()
		c := exec.CommandContext(ctx, cmd, args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", cmd, err, out)
		}
	}
	run("erlc", "-Werror", "sample.erl")
	run("elixir", "--erl", "+S 2:2", "-pa", ".", "-r", "sample.ex", "-e", `
 alias Fari.Actor_sample, as: Client
 {:error, :invalid_capacity} = :sample.start_link(1, 0)
 {:ok, parent} = Supervisor.start_link([{Client, epoch: 41, capacity: 2}], strategy: :one_for_one)
 [{_, tree, :supervisor, _}] = Supervisor.which_children(parent)
 {:ok, p, 41} = Client.worker(tree)
 event = %{id: 10, enabled: true, action: :Store, label: %{key: "a", text: "é"}}
 read = %{event | action: :Read}
 :ok = :sys.suspend(p)
 a = Client.send_request(p, event)
 b = Client.send_request(p, read)
 :timeout = Client.await(a,0)
 for _ <- 1..30, do: ({:error, :overloaded} = Client.send_request(p, read))
 {:message_queue_len, 2} = Process.info(p,:message_queue_len)
 :ok = :sys.resume(p)
 {:reply, {:ok, %{id: 10}}} = Client.await(b,3000)
 {:reply, {:ok, %{id: 10}}} = Client.await(a,3000)
 {:reply, {:ok, %{id: 10}}} = :sample.request(p,read,3000)
 {:error, :unadmitted} = GenServer.call(p, event)
 :ok = :sys.suspend(p)
 t = Client.send_request(p, read)
 Process.exit(p,:kill)
 {:error, _} = Client.await(t,3000)
 {:error, :noproc} = Client.send_request(p,read)
 q = Enum.find_value(1..100, fn _ ->
   case Client.worker(tree) do
     {:ok, q, 42} -> q
     _ -> Process.sleep(10); nil
   end
 end)
 true = is_pid(q) and q != p
 {:reply, {:ok, %{id: 42}}} = Client.await(Client.send_request(q, read),3000)
 :ok = Supervisor.stop(parent)
 false = Process.alive?(q)
 `)
}
