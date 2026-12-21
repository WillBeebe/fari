package codegen

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Use the unrelated storage actor that the OTP tests execute. In particular,
// the pattern 010 must match decimal ten, never octal eight.
func TestAsyncGoNative(t *testing.T) {
	mod := checkTestModule(t, otpTestSource, spec.TargetGoLibrary)
	src, d := EmitAsyncGo(mod, "sample")
	if d != nil {
		t.Fatal(d)
	}
	if again, d := EmitAsyncGo(mod, "sample"); d != nil || !bytes.Equal(again, src) {
		t.Fatalf("unstable async emission: %v", d)
	}
	runGeneratedLibTest(t, "sample", src, `package sample
import (
    "context"
    "testing"
    "time"
)

func TestSteps(t *testing.T) {
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    type result struct { reply Reply; err error }
    in, out := OpenActor(ctx, 5, func(r Reply, err error) result { return result{r,err} })
    label, err := NewLabel("key","é")
    if err != nil { t.Fatal(err) }
    event := func(id uint64, cmd Command) Event {
        v, err := NewEvent(id, cmd, true, label)
        if err != nil { t.Fatal(err) }
        return v
    }
    in <- event(8,CommandStore)
    in <- event(10,CommandStore)
    if r := <-out; r.err != nil || r.reply.Id() != 5 { t.Fatal(r) }
    if r := <-out; r.err != nil || r.reply.Id() != 10 { t.Fatal(r) }
    in <- Event{}
    in <- event(0,CommandRead)
    close(in)
    if r := <-out; r.err != ErrInvalidEvent { t.Fatal(r) }
    if r := <-out; r.err != nil || r.reply.Id() != 10 { t.Fatal(r) }
    if _,ok := <-out; ok || ctx.Err()!=nil { t.Fatal("did not drain cleanly") }
}
`)
}

func TestAsyncRejectsIncompatibleContracts(t *testing.T) {
	for _, tc := range []struct{ old, replacement string }{
		{"export refrain initial", "refrain initial"},
		{"initial(epoch: UInt)", "initial(epoch: Range<0,10>)"},
		{"next_turn(s: State, e: Event)", "next_turn(e: Event, s: State)"},
		{"export decision next_turn", "export decision other"},
		{"export decision next_turn", "export refrain actor_epoch(s: State) -> Bool ! {}\n    return true\nend\nexport decision next_turn"},
		{"key : Ascii<1,3>", "key : Bytes<1,3>"},
		{"key : Ascii<1,3>", "key : PCM<16000,1,320>"},
		{"key : Ascii<1,3>", "key : Window<UInt,4>"},
		{"record Label", "type OpenActor = Bool\nrecord Label"},
	} {
		mod := checkTestModule(t, strings.Replace(otpTestSource, tc.old, tc.replacement, 1), spec.TargetGoLibrary)
		for _, emit := range []func(*spec.ModuleIR, string) ([]byte, *spec.Diag){EmitAsyncGo, EmitAsyncErlang} {
			if _, d := emit(mod, "sample"); d == nil || d.Code != spec.ErrTarget {
				t.Fatalf("replacement %q must fail target admission, got %v", tc.replacement, d)
			}
		}
	}
}

func TestAsyncReservedIdentifiersGoAndOTP(t *testing.T) {
	// Case 1 exercises err/errors/fmt/context/utf8/len/init/builtins/types across
	// record fields, private refrains, parameters, and let bindings.
	const reservedLocalsAndRefrains = `fari 4

record State
    err : UInt
    utf8 : Utf8<0,48>
end
record Event
    errors : UInt
    fmt : Bool
    len : Utf8<0,48>
    context : Ascii<0,16>
end
record Reply
    err : UInt
    bool : Bool
end
record Step
    state : State
    reply : Reply
end

refrain err(errors: UInt, fmt: Event) -> Bool ! {}
    return fmt.fmt and (fmt.len != "") and (errors <= fmt.errors)
end

refrain errors(context: Utf8<0,48>, utf8: Ascii<0,16>) -> Bool ! {}
    return (context == "widen") or (utf8 == "ok")
end

refrain fmt(len: UInt, f4v1: UInt) -> Bool ! {}
    return len >= f4v1
end

refrain context(copy: UInt, append: Bool, make: Utf8<0,48>) -> Bool ! {}
    return append and (copy > 0) and (make != "")
end

refrain utf8(bool: Bool, string: Utf8<0,48>, uint64: UInt) -> Bool ! {}
    return bool and (uint64 > 0) and (string != "")
end

refrain len(any: Bool, error: UInt, nil: UInt) -> Bool ! {}
    return any and (error >= nil)
end

refrain init(bytes: UInt, strings: UInt) -> Bool ! {}
    return bytes <= strings
end

export refrain initial(epoch: UInt) -> State ! {}
    return State { err: epoch, utf8: "" }
end

export decision next_turn(s: State, e: Event) -> Step ! {}
    let err = err(s.err, e)
    let errors = errors(e.len, e.context)
    let fmt = fmt(e.errors, s.err)
    let context = context(e.errors, e.fmt, e.len)
    let utf8 = utf8(e.fmt, e.len, e.errors)
    let len = len(e.fmt, e.errors, s.err)
    let ok_init = init(s.err, e.errors)
    let hit = err and errors and fmt and context and utf8 and len and ok_init
    let next_val = if hit then e.errors else s.err
    let next_txt = if hit then e.len else s.utf8
    return Step {
        state: State { err: next_val, utf8: next_txt },
        reply: Reply { err: next_val, bool: hit }
    }
end
`

	// Case 2 exercises err/errors directly as decision/refrain parameters
	// (reproducing Round-2 Cogito witnesses seed-9 and seed-15).
	const reservedParams = `fari 4

record State
    err : UInt
    utf8 : Utf8<0,48>
end
record Event
    errors : UInt
    fmt : Bool
    len : Utf8<0,48>
    context : Ascii<0,16>
end
record Reply
    err : UInt
    bool : Bool
end
record Step
    state : State
    reply : Reply
end

refrain helper(err: UInt, errors: Event) -> Bool ! {}
    return errors.fmt and (len(errors.len) > 0) and (errors.errors >= err) and ((errors.len == "widen") or (errors.context == "ok"))
end

export refrain initial(err: UInt) -> State ! {}
    return State { err: err, utf8: "" }
end

export decision next_turn(err: State, errors: Event) -> Step ! {}
    let hit = helper(err.err, errors)
    let next_val = if hit then errors.errors else err.err
    let next_txt = if hit then errors.len else err.utf8
    return Step {
        state: State { err: next_val, utf8: next_txt },
        reply: Reply { err: next_val, bool: hit }
    }
end
`

	for _, tc := range []struct {
		name string
		src  string
	}{
		{"locals_refrains_fields", reservedLocalsAndRefrains},
		{"params_err_errors", reservedParams},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := checkTestModule(t, tc.src, spec.TargetGoLibrary)
			goSrc, d := EmitAsyncGo(mod, "sample")
			if d != nil {
				t.Fatalf("EmitAsyncGo: %v", d)
			}
			erlSrc, d := EmitAsyncErlang(mod, "sample")
			if d != nil {
				t.Fatalf("EmitAsyncErlang: %v", d)
			}

			// 1. Compile and run native Go async actor.
			runGeneratedLibTest(t, "sample", goSrc, `package sample
import (
	"context"
	"testing"
	"time"
)

func TestReservedIdents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type result struct { reply Reply; err error }
	in, out := OpenActor(ctx, 5, func(r Reply, err error) result { return result{r, err} })
	ev := func(n uint64, f bool, l, c string) Event {
		v, err := NewEvent(n, f, l, c)
		if err != nil { t.Fatal(err) }
		return v
	}
	events := []Event{
		ev(4, true, "widen", "no"),
		ev(9, true, "widen", "no"),
		ev(12, true, "other", "ok"),
		ev(15, false, "widen", "ok"),
	}
	want := []struct{ v uint64; b bool }{{5, false}, {9, true}, {12, true}, {12, false}}
	for i, w := range want {
		in <- events[i]
		r := <-out
		if r.err != nil || r.reply.Err() != w.v || r.reply.Bool() != w.b {
			t.Fatalf("turn %d: got %+v, want %+v", i, r, w)
		}
	}
	close(in)
	if _, ok := <-out; ok {
		t.Fatal("extra reply")
	}
}
`)

			// 2. Compile and run native OTP 27 async actor.
			required := os.Getenv("FARI_REQUIRE_OTP") == "1"
			for _, tool := range []string{"erl", "erlc"} {
				if _, err := exec.LookPath(tool); err != nil {
					if required {
						t.Fatalf("missing %s with FARI_REQUIRE_OTP=1: %v", tool, err)
					}
					t.Skipf("requires %s", tool)
				}
			}
			runOTP := func(dir, name string, args ...string) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, name, args...)
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s %v: %v\n%s", name, args, err, out)
				}
				return string(out)
			}
			dir := t.TempDir()
			ver := strings.TrimSpace(runOTP(dir, "erl", "+S", "2:2", "-noshell", "-eval", `io:put_chars(erlang:system_info(otp_release)), halt().`))
			if n, err := strconv.Atoi(ver); err != nil || n < 27 {
				if required {
					t.Fatalf("require OTP 27+, got %q", ver)
				}
				t.Skipf("requires OTP 27+, got %q", ver)
			}
			if err := os.WriteFile(filepath.Join(dir, "sample.erl"), erlSrc, 0600); err != nil {
				t.Fatal(err)
			}
			runOTP(dir, "erlc", "-Werror", "sample.erl")
			const driver = `
{ok, P} = sample:start_link(5),
Events = [
    #{errors => 4,  fmt => true,  len => <<"widen">>, context => <<"no">>},
    #{errors => 9,  fmt => true,  len => <<"widen">>, context => <<"no">>},
    #{errors => 12, fmt => true,  len => <<"other">>, context => <<"ok">>},
    #{errors => 15, fmt => false, len => <<"widen">>, context => <<"ok">>}
],
lists:foreach(fun(E) ->
    T = sample:send_request(P, E),
    {reply, {ok, #{err := V, bool := B}}} = gen_server:wait_response(T, 5000),
    io:format("~B ~p~n", [V, B])
end, Events),
ok = sample:stop(P), halt().`
			got := runOTP(dir, "erl", "+S", "2:2", "-noshell", "-pa", dir, "-eval", driver)
			const want = "5 false\n9 true\n12 true\n12 false\n"
			if got != want {
				t.Fatalf("OTP output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
