package fari4_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestTextLiteralPatterns(t *testing.T) {
	const template = `fari 4
export decision cue(text: %s) -> Bool ! {}
    return match text
        "%s" -> true
        _ -> false
    end
end
`
	for _, tc := range []struct{ typ, literal, want string }{
		{"Ascii<1,8>", "together", ""},
		{"Utf8<1,8>", "together", ""},
		{"Utf8<2,2>", `\u00e9`, ""},
		{"Utf8<1,1>", `\u00e9`, "F4-BOUND"},
		{"Utf8<1,7>", "together", "F4-BOUND"},
		{"Utf8<9,48>", "together", "F4-BOUND"},
		{"Utf8<1,8>", `\xff`, "invalid UTF-8"},
		{"Ascii<1,8>", `\u00e9`, "F4-TYPE"},
		{"Bytes<1,8>", "together", "F4-TYPE"},
	} {
		err := fari4.Check([]byte(fmt.Sprintf(template, tc.typ, tc.literal)))
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("match %s with %q: got %v, want %q", tc.typ, tc.literal, err, tc.want)
		}
	}
}

func TestTextLiteralContextDoesNotConvertBindings(t *testing.T) {
	src := []byte(`fari 4
export decision cue(text: Ascii<1,8>) -> Utf8<1,8> ! {}
    return text
end
`)
	if err := fari4.Check(src); err == nil || !strings.Contains(err.Error(), "F4-TYPE") {
		t.Fatalf("expected byte family mismatch for a nonliteral, got %v", err)
	}
}

func TestTextLiteralComparisons(t *testing.T) {
	const template = `fari 4
export decision cue(text: %s) -> Bool ! {}
    return %s
end
`
	for _, tc := range []struct {
		typ, literal, want string
	}{
		{"Utf8<0,48>", "widen", ""},
		{"Utf8<0,48>", "", ""},
		{"Utf8<0,48>", `\u00e9`, ""},
		{"Utf8<1,4>", "", ""},
		{"Utf8<1,4>", "longer", ""},
		{"Ascii<0,48>", "widen", ""},
		{"Ascii<0,48>", "", ""},
		{"Ascii<1,8>", `\u00e9`, "F4-TYPE"},
		{"Utf8<0,48>", `\xff`, "invalid UTF-8"},
		{"Bytes<0,48>", "widen", "F4-TYPE"},
		{"Bytes<0,48>", "", "F4-TYPE"},
		{"Bytes<0,48>", `\u00e9`, "F4-TYPE"},
	} {
		for _, op := range []string{"==", "!="} {
			exprs := []string{
				fmt.Sprintf(`text %s "%s"`, op, tc.literal),
				fmt.Sprintf(`"%s" %s text`, tc.literal, op),
			}
			for _, expr := range exprs {
				src := []byte(fmt.Sprintf(template, tc.typ, expr))
				mod, err := fari4.CheckWithProfile(src, "compare.fari", spec.DefaultProfile())
				if tc.want == "" {
					if err != nil {
						t.Errorf("compare (%s) %s: unexpected error %v", tc.typ, expr, err)
						continue
					}
					if err := fari4.VerifyModule(mod); err != nil {
						t.Errorf("recheck (%s) %s: unexpected error %v", tc.typ, expr, err)
					}
				} else if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("compare (%s) %s: got %v, want %q", tc.typ, expr, err, tc.want)
				}
			}
		}
	}

	// Non-literal Ascii and Utf8 bindings must remain incompatible.
	for _, expr := range []string{"a == u", "u == a", "a != u", "u != a"} {
		src := []byte(fmt.Sprintf(`fari 4
export decision cmp(a: Ascii<0,48>, u: Utf8<0,48>) -> Bool ! {}
    return %s
end
`, expr))
		if err := fari4.Check(src); err == nil || !strings.Contains(err.Error(), "F4-TYPE") {
			t.Errorf("nonliteral compare %q: got %v, want F4-TYPE", expr, err)
		}
	}

	// Mixed literal comparisons must be symmetric and still reject invalid UTF-8.
	for _, tc := range []struct{ expr, want string }{
		{`"widen" == "\u00e9"`, ""},
		{`"\u00e9" == "widen"`, ""},
		{`"widen" != "\u00e9"`, ""},
		{`"\xff" == "widen"`, "invalid UTF-8"},
		{`"widen" == "\xff"`, "invalid UTF-8"},
	} {
		src := []byte(fmt.Sprintf(`fari 4
export decision cmp() -> Bool ! {}
    return %s
end
`, tc.expr))
		err := fari4.Check(src)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("literal compare %s: got %v, want %q", tc.expr, err, tc.want)
		}
	}
}

func TestTextLiteralCompareAsyncParity(t *testing.T) {
	const src = `fari 4

record State
    hits : UInt
end
record Event
    text : Utf8<0,48>
end
record Reply
    hits : UInt
    flag : Bool
end
record Step
    state : State
    reply : Reply
end

refrain classify(e: Event) -> Bool ! {}
    let is_widen = (e.text == "widen") and ("widen" == e.text)
    let is_nonempty = (e.text != "") and ("" != e.text)
    let is_accent = (e.text == "\u00e9") and ("\u00e9" == e.text)
    return (is_widen or is_accent) and is_nonempty
end

export refrain initial(epoch: UInt) -> State ! {}
    return State { hits: epoch }
end

export decision next_turn(s: State, e: Event) -> Step ! {}
    let hit = classify(e)
    let next = if hit then s.hits else 0
    return Step {
        state: State { hits: next },
        reply: Reply { hits: next, flag: hit }
    }
end
`
	mod, err := fari4.CheckWithProfile([]byte(src), "utf8_compare.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("CheckWithProfile: %v", err)
	}
	if err := fari4.VerifyModule(mod); err != nil {
		t.Fatalf("VerifyModule: %v", err)
	}

	inputs := []string{"widen", "", "other", "\u00e9", "widen"}
	wantFlags := []bool{true, false, false, true, true}

	// 1. Reference interpreter
	stateRes, err := interp.Eval(mod, "initial", []interp.Value{interp.UintVal(7)}, interp.DefaultConfig())
	if err != nil {
		t.Fatalf("interp initial: %v", err)
	}
	state := stateRes.Value
	wantLines := make([]string, 0, len(inputs))
	for i, text := range inputs {
		ev := interp.RecordVal(map[string]interp.Value{"text": interp.StringVal(text)})
		stepRes, err := interp.Eval(mod, "next_turn", []interp.Value{state, ev}, interp.DefaultConfig())
		if err != nil {
			t.Fatalf("interp next_turn[%d]: %v", i, err)
		}
		state = stepRes.Value.Fields["state"]
		rep := stepRes.Value.Fields["reply"].Fields
		if rep["flag"].Bool != wantFlags[i] {
			t.Fatalf("interp turn %d (%q): flag=%v, want %v", i, text, rep["flag"].Bool, wantFlags[i])
		}
		wantLines = append(wantLines, fmt.Sprintf("%d %v", rep["hits"].Uint, rep["flag"].Bool))
	}
	wantOut := strings.Join(wantLines, "\n") + "\n"

	// 2. Native Go async actor
	goSrc, err := fari4.CompileAsyncGo([]byte(src), "sample")
	if err != nil {
		t.Fatalf("CompileAsyncGo: %v", err)
	}
	erlSrc, err := fari4.CompileAsyncErlang([]byte(src), "sample")
	if err != nil {
		t.Fatalf("CompileAsyncErlang: %v", err)
	}

	dir := t.TempDir()
	sampleDir := filepath.Join(dir, "sample")
	if err := os.Mkdir(sampleDir, 0700); err != nil {
		t.Fatal(err)
	}
	traceData, err := json.Marshal(struct {
		Epoch  uint64   `json:"epoch"`
		Events []string `json:"events"`
	}{Epoch: 7, Events: inputs})
	if err != nil {
		t.Fatal(err)
	}
	const goDriver = `package main
import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"example.com/utf8cmp/sample"
)
func main() {
	var t struct {
		Epoch  uint64
		Events []string
	}
	if err := json.NewDecoder(os.Stdin).Decode(&t); err != nil {
		panic(err)
	}
	in, out := sample.OpenActor(context.Background(), t.Epoch, func(r sample.Reply, err error) sample.Reply {
		if err != nil {
			panic(err)
		}
		return r
	})
	for _, text := range t.Events {
		msg, err := sample.NewEvent(text)
		if err != nil {
			panic(err)
		}
		in <- msg
		r := <-out
		fmt.Println(r.Hits(), r.Flag())
	}
	close(in)
}
`
	for name, data := range map[string][]byte{
		"go.mod":          []byte("module example.com/utf8cmp\n\ngo 1.24\n"),
		"sample/actor.go": goSrc,
		"main.go":         []byte(goDriver),
		"sample.erl":      erlSrc,
		"trace.json":      traceData,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	runCmd := func(stdin []byte, name string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		cmd.Stdin = bytes.NewReader(stdin)
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}

	runCmd(nil, "go", "build", "-mod=readonly", "-o", "actor", ".")
	goOut := runCmd(traceData, filepath.Join(dir, "actor"))
	if goOut != wantOut {
		t.Fatalf("Go async output mismatch:\ngot:\n%s\nwant:\n%s", goOut, wantOut)
	}

	// 3. Native OTP 27+ async actor
	required := os.Getenv("FARI_REQUIRE_OTP") == "1"
	for _, tool := range []string{"erl", "erlc"} {
		if _, err := exec.LookPath(tool); err != nil {
			if required {
				t.Fatalf("missing %s with FARI_REQUIRE_OTP=1: %v", tool, err)
			}
			t.Skipf("requires %s", tool)
		}
	}
	ver := strings.TrimSpace(runCmd(nil, "erl", "+S", "2:2", "-noshell", "-eval", `io:put_chars(erlang:system_info(otp_release)), halt().`))
	if n, err := strconv.Atoi(ver); err != nil || n < 27 {
		if required {
			t.Fatalf("require OTP 27+, got %q", ver)
		}
		t.Skipf("requires OTP 27+, got %q", ver)
	}

	runCmd(nil, "erlc", "-Werror", "sample.erl")
	const otpDriver = `
{ok, Data} = file:read_file("trace.json"),
#{<<"epoch">> := Epoch, <<"events">> := Events} = json:decode(Data),
{ok, P} = sample:start_link(Epoch),
lists:foreach(fun(T) ->
    Ticket = sample:send_request(P, #{text => T}),
    {reply, {ok, #{hits := Hits, flag := Flag}}} = gen_server:wait_response(Ticket, 5000),
    io:format("~B ~p~n", [Hits, Flag])
end, Events),
ok = sample:stop(P), halt().`
	otpOut := runCmd(nil, "erl", "+S", "2:2", "-noshell", "-pa", dir, "-eval", otpDriver)
	if otpOut != wantOut {
		t.Fatalf("OTP async output mismatch:\ngot:\n%s\nwant:\n%s", otpOut, wantOut)
	}
}
