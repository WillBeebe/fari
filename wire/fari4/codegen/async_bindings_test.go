package codegen

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Distinct Fari spellings can lower to the same Go identifier. Each accepted
// event also changes the state so invalid admission is visible on the next turn.
const bindingsActor = `fari 4
record State
    id : UInt
end
record Event
    label : Ascii<1,1>
end
record Reply
    prior : UInt
    ok : Bool
end
record Step
    state : State
    reply : Reply
end

refrain compare_ids(first_id: UInt, firstId: UInt) -> Bool ! {}
    return first_id != firstId
end
export refrain initial(epoch: UInt) -> State ! {}
    return State { id: epoch }
end
export decision next_turn(s: State, e: Event) -> Step ! {}
    let first_id = 9
    let checked = match s.id
        firstId -> first_id == 9
    end
    let checked = checked and compare_ids(first_id, s.id)
    let small = match 100
        n -> n >= s.id
    end
    let full = match 18446744073709551615
        18446744073709551615 -> true
    end
    return Step { state: State { id: 1 }, reply: Reply { prior: s.id, ok: checked and small and full } }
end
`

func TestAsyncGoNestedConditionalReturn(t *testing.T) {
	mod := checkTestModule(t, `fari 4
export decision nested(outer: Bool, inner: Bool) -> Bool ! {}
    if outer
        if inner
            return true
        end
    end
    return false
end
`, spec.TargetGoLibrary)
	gen, d := EmitGoLibrary(mod, LibraryOptions{Package: "sample"})
	if d != nil {
		t.Fatal(d)
	}
	runGeneratedLibTest(t, "sample", gen, `package sample
import "testing"
func TestNested(t *testing.T) {
    for _, outer := range []bool{false, true} {
        for _, inner := range []bool{false, true} {
            if got, err := Nested(outer, inner); err != nil || got != (outer && inner) {
                t.Fatalf("Nested(%v, %v) = %v, %v", outer, inner, got, err)
            }
        }
    }
}
`)
}

func TestAsyncGoBindingsAndPrintableASCII(t *testing.T) {
	mod := checkTestModule(t, bindingsActor, spec.TargetGoLibrary)
	gen, d := EmitAsyncGo(mod, "sample")
	if d != nil {
		t.Fatal(d)
	}
	runGeneratedLibTest(t, "sample", gen, `package sample

import (
    "context"
    "testing"
    "time"
)

func TestAdmissionAndBindings(t *testing.T) {
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    type result struct { reply Reply; err error }
    in, out := OpenActor(ctx, 0, func(r Reply, err error) result { return result{r, err} })
    defer close(in)
    var prior uint64
    for b := 0; b < 256; b++ {
        text := string([]byte{byte(b)})
        valid := b >= 32 && b <= 126
        if _, err := NewEvent(text); (err == nil) != valid {
            t.Fatalf("constructor byte %d: %v", b, err)
        }
        // Exercise the mailbox validator independently of the constructor.
        select {
        case in <- Event{label: text}:
        case <-ctx.Done():
            t.Fatal(ctx.Err())
        }
        got, open := <-out
        if !open { t.Fatal("actor stopped early") }
        if !valid {
            if got.err != ErrInvalidEvent { t.Fatalf("byte %d: %v", b, got.err) }
            continue
        }
        if got.err != nil || !got.reply.Ok() || got.reply.Prior() != prior {
            t.Fatalf("byte %d: got %+v, want true and prior %d", b, got, prior)
        }
        prior = 1
    }
}
`)
}

func TestAsyncOTPBindingsAndPrintableASCII(t *testing.T) {
	for _, tool := range []string{"erlc", "erl"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("FARI_REQUIRE_OTP") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s", tool)
		}
	}
	mod := checkTestModule(t, bindingsActor, spec.TargetGoLibrary)
	gen, d := EmitAsyncErlang(mod, "sample")
	if d != nil {
		t.Fatal(d)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample.erl"), gen, 0600); err != nil {
		t.Fatal(err)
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
	run("erl", "+S", "2:2", "-noshell", "-eval", `
        {ok, P} = sample:start_link(0),
        lists:foldl(fun(B, Prior) ->
            T = sample:send_request(P, #{label => <<B>>}),
            Answer = gen_server:wait_response(T, 3000),
            if B >= 32, B =< 126 ->
                {reply,{ok,#{prior := Prior, ok := true}}} = Answer,
                1;
            true ->
                {reply,{error,invalid_event}} = Answer,
                Prior
            end
        end, 0, lists:seq(0,255)),
        ok = sample:stop(P),
        halt().`)
}

func TestAsyncGoRejectsDeclarationCollisions(t *testing.T) {
	for _, tc := range []struct{ name, declaration string }{
		{"OpenActor", "choice Open\n    Actor\nend\n"},
		{"NewEvent", "export refrain new_event() -> Bool ! {}\n    return true\nend\n"},
		{"Extra.Validate", "record Extra\n    validate : Bool\nend\n"},
		{"Extra.FirstId", "record Extra\n    first_id : Bool\n    firstId : Bool\nend\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := checkTestModule(t, bindingsActor+tc.declaration, spec.TargetGoLibrary)
			_, d := EmitAsyncGo(mod, "sample")
			if d == nil || d.Code != spec.ErrTarget || !strings.Contains(d.Message, tc.name) {
				t.Fatalf("want target diagnostic for collision with %s, got %v", tc.name, d)
			}
		})
	}
}
