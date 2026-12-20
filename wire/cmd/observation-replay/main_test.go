package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/internal/observation"
)

func TestRejectedTraces(t *testing.T) {
	for _, input := range []string{
		`{}`, `{"events":null}`, `{"events":[]} {}`,
		`{"events":[{"lane":"Cue","unknown":true}]}`,
		`{"events":[{"lane":"Video","seq":18446744073709551616}]}`,
		`{"events":[` + strings.Repeat("{},", maxEvents) + "{}]}",
		`{"events":[{"lane":"Cue","cue":"` + "\xff" + `"}]}`,
	} {
		if _, err := parse([]byte(input)); err == nil {
			t.Errorf("accepted malformed trace %q", input)
		}
	}
	for _, m := range []observation.Measurement{
		{Lane: "Unknown"},
		{Lane: "Cue", Cue: strings.Repeat("é", 25)},
	} {
		if _, err := runGo(t.Context(), trace{Events: []observation.Measurement{m}}); err == nil {
			t.Errorf("accepted out-of-schema measurement %+v", m)
		}
	}
}

const actorFile = "../../internal/observation/internal/mediapolicy/actor.fari"

func requireOTP(t *testing.T, extra ...string) {
	t.Helper()
	required := os.Getenv("FARI_REQUIRE_OTP") == "1"
	if testing.Short() && !required {
		t.Skip("runs a native OTP VM")
	}
	for _, tool := range append([]string{"erl", "erlc"}, extra...) {
		if _, err := exec.LookPath(tool); err != nil {
			if required {
				t.Fatal(err)
			}
			t.Skipf("requires %s", tool)
		}
	}
	version := nativeCommand(t, "erl", "+S", "2:2", "-noshell", "-eval", `io:put_chars(erlang:system_info(otp_release)), halt().`)
	if n, err := strconv.Atoi(strings.TrimSpace(string(version))); err != nil || n < 27 {
		if required {
			t.Fatalf("require OTP 27+ for JSON replay, got %q", version)
		}
		t.Skip("OTP 27+ provides the json module")
	}
}

func nativeCommand(t *testing.T, tool string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	data, err := exec.CommandContext(ctx, tool, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", tool, err, data)
	}
	return data
}

func compileOTP(t *testing.T) string {
	t.Helper()
	requireOTP(t)
	src, err := os.ReadFile(actorFile)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := fari4.CompileAsyncErlang(src, "media_actor")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "media_actor.erl")
	if err := os.WriteFile(path, mod, 0600); err != nil {
		t.Fatal(err)
	}
	nativeCommand(t, "erlc", "-Werror", "-o", dir, path, "observation_runner.erl")

	return dir
}

func TestCompiledReplay(t *testing.T) {
	dir := compileOTP(t)
	// Two requests in flight, a trailing odd request, UTF-8, exact UInt
	// upper bounds, and a fresh actor for the same epoch on the next line.
	const input = `{"epoch":18446744073709551615,"events":[{"lane":"Cue","epoch":18446744073709551615,"cue":"同時"},{"lane":"Video","epoch":18446744073709551615,"seq":18446744073709551615},{"lane":"Seal","epoch":18446744073709551615}]}
{"epoch":18446744073709551615,"events":[{"lane":"Stop","epoch":18446744073709551615,"invalid":true},{"lane":"Stop","epoch":18446744073709551615}]}
{"events":[]}
`
	var out bytes.Buffer
	if err := run(strings.NewReader(input), &out, dir, strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "digest") || out.Len() > 0 {
		t.Fatalf("unmatched source digest yielded %s, %v", out.String(), err)
	}
	if err := run(strings.NewReader(input), &out, dir, observation.SourceSHA256); err != nil {
		t.Fatal(err)
	}
	for _, expected := range [][]report{
		{{State: "waiting"}, {State: "gap"}, {State: "incomplete"}},
		{{State: "invalid"}, {State: "cancelled"}},
		{},
	} {
		line, err := out.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var got result
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatal(err)
		}
		if got.Go == nil || got.OTP == nil || !slices.Equal(got.Go, expected) || !slices.Equal(got.OTP, expected) {
			t.Fatalf("got %s, want %v on both backends", line, expected)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("extra output %q", out.String())
	}
}
