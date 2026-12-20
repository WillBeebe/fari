package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/fari4"
)

// Both native drivers accept only data. They see the same trace, in
// order, through the generated asynchronous API of a fresh actor.
const goDriver = `package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"example.com/faridiff/sample"
)

func main() {
	var t struct {
		Epoch  uint64
		Events []struct {
			Value uint64
			Flag  bool
			Text  string
		}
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
	for _, e := range t.Events {
		msg, err := sample.NewEvent(e.Value, e.Flag, e.Text)
		if err != nil {
			panic(err)
		}
		in <- msg
		r, ok := <-out
		if !ok {
			panic("missing reply")
		}
		fmt.Println(r.Value(), r.Flag())
	}
	close(in)
	if _, ok := <-out; ok {
		panic("extra reply")
	}
}
`

const goMod = "module example.com/faridiff\n\ngo 1.22\n"

const otpDriver = `
{ok, Data} = file:read_file("trace.json"),
#{<<"epoch">> := Epoch, <<"events">> := Events} = json:decode(Data),
{ok, P} = sample:start_link(Epoch),
lists:foreach(fun(#{<<"value">> := V, <<"flag">> := F, <<"text">> := T}) ->
    Ticket = sample:send_request(P, #{value=>V,flag=>F,text=>T}),
    {reply,{ok,#{value:=New,flag:=Result}}} = gen_server:wait_response(Ticket,5000),
    io:format("~B ~p~n",[New,Result])
end,Events),
ok = sample:stop(P), halt().`

type finding struct {
	Stage   string `json:"stage"`
	Backend string `json:"backend"`
	Class   string `json:"class"`
	Detail  string `json:"detail"`
	Turn    int    `json:"turn,omitempty"`
}

// A shorter example must still expose the same kind of discrepancy on
// the same target. The first failing turn can change when events are deleted.
func (f *finding) sameFailure(other *finding) bool {
	return other != nil && f.Stage == other.Stage && f.Backend == other.Backend && f.Class == other.Class &&
		(f.Class != "" || f.Detail == other.Detail)
}

func backends(goFailed, otpFailed bool) string {
	if goFailed && otpFailed {
		return "go+otp"
	}
	if goFailed {
		return "go"
	}
	return "otp"
}

func nativeFailure(stage string, goErr, otpErr error) *finding {
	return &finding{
		Stage: stage, Backend: backends(goErr != nil, otpErr != nil), Class: "error",
		Detail: fmt.Sprintf("Go %v, OTP %v", goErr, otpErr),
	}
}

func isInfraErr(err error) bool {
	if err == nil {
		return false
	}
	// Both go build and erlc reduce host storage errors to exit status 1.
	// They cannot serve as evidence of a compiler discrepancy.
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "disk quota exceeded") ||
		strings.Contains(msg, "no space left on device") ||
		errors.Is(err, exec.ErrNotFound) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled)
}

func execute(dir string, input []byte, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w\n%s%s", name, err, stderr.Bytes(), output)
	}
	return string(output), nil
}

func marshalTrace(epoch uint64, events []event) ([]byte, error) {
	if events == nil {
		events = []event{}
	}
	return json.Marshal(struct {
		Epoch  uint64  `json:"epoch"`
		Events []event `json:"events"`
	}{
		Epoch:  epoch,
		Events: events,
	})
}

func native(t trial, want []reply) (*finding, error) {
	src := []byte(t.Source)
	goSrc, goErr := fari4.CompileAsyncGo(src, "sample")
	erlSrc, erlErr := fari4.CompileAsyncErlang(src, "sample")
	if goErr != nil || erlErr != nil {
		return nativeFailure("emit", goErr, erlErr), nil
	}
	dir, err := os.MkdirTemp("", "faridiff-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.MkdirAll(filepath.Join(dir, "sample"), 0o700); err != nil {
		return nil, err
	}
	data, err := marshalTrace(t.Epoch, t.Events)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"go.mod":          []byte(goMod),
		"main.go":         []byte(goDriver),
		"sample/actor.go": goSrc,
		"sample.erl":      erlSrc,
		"trace.json":      data,
	}
	for path, b := range files {
		if err := os.WriteFile(filepath.Join(dir, path), b, 0o600); err != nil {
			return nil, err
		}
	}
	_, gerr := execute(dir, nil, "go", "build", "-mod=readonly", "-buildvcs=false", "-o", "actor", ".")
	_, eerr := execute(dir, nil, "erlc", "sample.erl")
	if isInfraErr(gerr) {
		return nil, fmt.Errorf("native compilation: Go %w", gerr)
	}
	if isInfraErr(eerr) {
		return nil, fmt.Errorf("native compilation: OTP %w", eerr)
	}
	if gerr != nil || eerr != nil {
		return nativeFailure("compile", gerr, eerr), nil
	}
	g, gerr := execute(dir, data, filepath.Join(dir, "actor"))
	e, eerr := execute(dir, nil, "erl", "+S", "2:2", "-noshell", "-pa", dir, "-eval", otpDriver)
	if isInfraErr(gerr) {
		return nil, fmt.Errorf("native run: Go %w", gerr)
	}
	if isInfraErr(eerr) {
		return nil, fmt.Errorf("native run: OTP %w", eerr)
	}
	if gerr != nil || eerr != nil {
		return nativeFailure("run", gerr, eerr), nil
	}
	return compare(want, g, e)
}

func compare(want []reply, goText, otpText string) (*finding, error) {
	parse := func(backend, text string) ([]reply, *finding) {
		bad := func(class, detail string) *finding {
			return &finding{Stage: "reply", Backend: backend, Class: class, Detail: detail}
		}
		if len(want) == 0 {
			if text == "" {
				return nil, nil
			}
			return nil, bad("count", fmt.Sprintf("expected 0 replies, got %q", text))
		}
		trimmed := strings.TrimSuffix(text, "\n")
		if trimmed == "" {
			return nil, bad("count", fmt.Sprintf("expected %d replies, got 0", len(want)))
		}
		lines := strings.Split(trimmed, "\n")
		if len(lines) != len(want) {
			return nil, bad("count", fmt.Sprintf("expected %d replies, got %d", len(want), len(lines)))
		}
		out := make([]reply, len(want))
		for i, line := range lines {
			r := &out[i]
			if _, err := fmt.Sscan(line, &r.Value, &r.Flag); err != nil || fmt.Sprint(r.Value, " ", r.Flag) != line {
				return nil, bad("malformed", fmt.Sprintf("malformed reply %q", line))
			}
		}
		return out, nil
	}
	g, f := parse("go", goText)
	if f != nil {
		return f, nil
	}
	e, f := parse("otp", otpText)
	if f != nil {
		return f, nil
	}
	for i, r := range want {
		if g[i] != r || e[i] != r {
			return &finding{
				Stage:   "reply",
				Backend: backends(g[i] != r, e[i] != r),
				Class:   "mismatch",
				Detail:  fmt.Sprintf("interpreter %v, Go %v, OTP %v", r, g[i], e[i]),
				Turn:    i + 1,
			}, nil
		}
	}
	return nil, nil
}
