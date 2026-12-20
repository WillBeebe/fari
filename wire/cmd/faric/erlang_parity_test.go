package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/notation"
)

func fariASCII(s string) []uint16 {
	tokens := make([]uint16, 0, len(s)*2)
	for i := 0; i < len(s); i++ {
		hi, lo := notation.ByteSymbols(s[i])
		tokens = append(tokens, hi, lo)
	}
	return tokens
}

func formatErlangTokens(tokens []uint16) string {
	parts := make([]string, len(tokens))
	for i, n := range tokens {
		parts[i] = strconv.Itoa(int(n))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func TestFaricErlangActorsCodegenParity(t *testing.T) {
	moduleDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(moduleDir, "..", "examples", "actors.fari")
	srcBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	outPath := filepath.Join(dir, "actors_parity.erl")
	if err := command([]string{"erlang", "-o", outPath, srcPath}); err != nil {
		t.Fatalf("faric erlang failed: %v", err)
	}
	generated, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}

	// Verify CLI output matches direct compiler.CompileErlang byte-for-byte
	// and produces deterministic output on repeated invocations.
	direct, err := compiler.CompileErlang(srcBytes, "actors_parity")
	if err != nil {
		t.Fatalf("compiler.CompileErlang failed: %v", err)
	}
	if !bytes.Equal(generated, direct) {
		t.Fatalf("CLI faric erlang output differs from compiler.CompileErlang")
	}

	outPath2 := filepath.Join(dir, "actors_parity_repeat.erl")
	if err := command([]string{"erlang", "-o", outPath2, srcPath}); err != nil {
		t.Fatalf("second faric erlang failed: %v", err)
	}
	generated2, err := os.ReadFile(outPath2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(
		bytes.Replace(generated, []byte("'actors_parity'"), []byte("'actors_parity_repeat'"), 1),
		generated2,
	) {
		t.Fatalf("faric erlang output is not deterministic across runs")
	}

	// Verify structural OTP gen_server invariants for examples/actors.fari.
	code := string(generated)
	for _, needle := range []string{
		"-module('actors_parity').",
		"-behaviour(gen_server).",
		"-export([run/0, init/1, handle_call/3, handle_cast/2]).",
		"react('singer', 'say', _Word, _Previous) ->",
		"{'refer', [6, 1, 6, 7, 6, 1, 6, 9, 6, 14]}",
		"{'echo', _Word}",
		"with_actors([{'caller', 'caller'}, {'worker_a', 'singer'}, {'worker_b', 'singer'}], #{})",
		"Ticket_low = gen_server:send_request(maps:get('caller', _Actors), {send, maps:get('worker_a', _Actors), 'say', [6, 12, 6, 15, 7, 7]}),",
		"Ticket_high = gen_server:send_request(maps:get('caller', _Actors), {send, maps:get('worker_b', _Actors), 'say', [6, 8, 6, 9, 6, 7, 6, 8]}),",
		"Ticket_encore = gen_server:send_request(maps:get('caller', _Actors), {send, maps:get('worker_a', _Actors), 'say', _Value_heard}),",
		"[{'high', Reply2}, {'low', Reply3}, {'encore', Reply5}].",
	} {
		if !strings.Contains(code, needle) {
			t.Errorf("generated Erlang missing expected fragment %q", needle)
		}
	}

	// Verify default module name when emitting without -o (stdout uses fari_actors).
	defaultMod, err := compiler.CompileErlang(srcBytes, "fari_actors")
	if err != nil {
		t.Fatalf("default module CompileErlang failed: %v", err)
	}
	if !strings.HasPrefix(string(defaultMod), "-module('fari_actors').\n") {
		t.Fatalf("unexpected default module header: %q", strings.SplitN(string(defaultMod), "\n", 2)[0])
	}

	// Compile with erlc -Werror and verify live OTP execution parity if Erlang/OTP is installed.
	t.Run("otp_execution", func(t *testing.T) {
		erl, erlc := requireTool(t, "erl"), requireTool(t, "erlc")
		checkedProcess(t, dir, erlc, "-Werror", "actors_parity.erl")

		wantHigh := formatErlangTokens(fariASCII("high"))
		wantLow := formatErlangTokens(fariASCII("low"))
		wantAgain := formatErlangTokens(fariASCII("again"))

		// 1. Verify canonical await-order receipts from actors_parity:run().
		evalCanonical := fmt.Sprintf(
			"[{'high',{'echo',%s}},{'low',{'echo',%s}},{'encore',{'refer',%s}}] = actors_parity:run(), halt().",
			wantHigh, wantLow, wantAgain,
		)
		checkedProcess(t, dir, erl, "-noshell", "-pa", dir, "-eval", evalCanonical)

		// 2. Verify live OTP gen_server error handling and per-sender history isolation.
		evalIsolation := fmt.Sprintf(
			`{ok, C1} = gen_server:start_link(actors_parity, caller, []),
			 {ok, C2} = gen_server:start_link(actors_parity, caller, []),
			 {ok, S} = gen_server:start_link(actors_parity, singer, []),
			 {ok, {echo, %s}} = gen_server:call(C1, {send, S, say, %s}),
			 {ok, {refer, %s}} = gen_server:call(C1, {send, S, say, %s}),
			 {ok, {echo, %s}} = gen_server:call(C2, {send, S, say, %s}),
			 {error, invalid_request} = gen_server:call(C1, {send, S, say, []}),
			 {error, invalid_request} = gen_server:call(C1, unexpected),
			 ok = gen_server:stop(C1),
			 ok = gen_server:stop(C2),
			 ok = gen_server:stop(S),
			 halt().`,
			wantLow, wantLow, wantAgain, wantLow, wantLow, wantLow,
		)
		checkedProcess(t, dir, erl, "-noshell", "-pa", dir, "-eval", evalIsolation)

		// 3. Cross-check Erlang runtime output against native Go actor execution.
		if testing.Short() {
			return
		}
		t.Setenv("FARI_WIRE", moduleDir)
		goBin := filepath.Join(dir, "actors_go")
		if err := command([]string{"build", "-target", "go", "-o", goBin, srcPath}); err != nil {
			t.Fatalf("faric build -target go failed: %v", err)
		}
		receipts, err := actor.DecodeResults(checkedProcess(t, dir, goBin, "-json"))
		if err != nil {
			t.Fatalf("actor.DecodeResults failed: %v", err)
		}
		if len(receipts) != 3 {
			t.Fatalf("expected 3 receipts from actors.fari, got %d", len(receipts))
		}
		var expected []string
		for _, r := range receipts {
			expected = append(expected, fmt.Sprintf("{'%s',{'%s',%s}}", r.Ticket, r.Response.Kind, formatErlangTokens(r.Response.Tokens)))
		}
		evalParity := "[" + strings.Join(expected, ",") + "] = actors_parity:run(), halt()."
		checkedProcess(t, dir, erl, "-noshell", "-pa", dir, "-eval", evalParity)
	})
}

func TestFaricErlangModuleValidation(t *testing.T) {
	moduleDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(moduleDir, "..", "examples", "actors.fari")
	dir := t.TempDir()

	// Invalid Erlang module name (uppercase / hyphen) must be rejected.
	if err := command([]string{"erlang", "-o", filepath.Join(dir, "Bad-Module.erl"), srcPath}); err == nil {
		t.Fatalf("expected error for invalid Erlang module name")
	}

	// Non-actor Fari program must be rejected by faric erlang.
	nonActor := filepath.Join(moduleDir, "..", "examples", "first.fari")
	if err := command([]string{"erlang", "-o", filepath.Join(dir, "non_actor.erl"), nonActor}); err == nil {
		t.Fatalf("expected error for non-actor Fari source")
	}
}
