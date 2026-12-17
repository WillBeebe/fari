package compare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/score"
)

func TestCompareActorPrograms(t *testing.T) {
	dir := t.TempDir()
	stub := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fixture := func(seed string) actor.Result {
		id := func(n int) string { return strings.Repeat(seed[n:n+1], 64) }
		return actor.Result{
			From: "ada", To: "luna", Ticket: "knock", ReplyLine: 8,
			Request:  link.Receipt{ID: id(0), Root: id(1), From: "a", Seq: 1, Kind: "say", Tokens: []uint16{4, 1}},
			Response: link.Receipt{ID: id(2), Root: id(3), From: "b", Seq: 2, Kind: "echo", Tokens: []uint16{4, 2}, ReplyTo: id(0)},
		}
	}
	lines := func(rows ...actor.Result) string {
		var b bytes.Buffer
		for _, r := range rows {
			if err := json.NewEncoder(&b).Encode(r); err != nil {
				t.Fatal(err)
			}
		}
		return b.String()
	}
	program := func(name string, rows ...actor.Result) string {
		return stub(name, "[ \"$#\" = 5 ]\n[ \"$1\" = -json ]\n[ \"$2\" = -timeout ]\n[ \"$3\" = 2s ]\n[ \"$4\" = -memory ]\n[ \"$5\" = 'test store' ]\nprintf '%s' '"+lines(rows...)+"'")
	}
	a, b := fixture("1234"), fixture("abcd")
	goPath := program("go", a)
	var out bytes.Buffer
	wav := filepath.Join(dir, "output.wav")
	compare := func(peer string, format string) error {
		out.Reset()
		return Actors(goPath, peer, []string{"-timeout", "2s", "-memory", "test store", format, "-wav", wav}, &out, io.Discard)
	}
	for _, change := range []func(*actor.Result){
		func(r *actor.Result) { r.From = "other" },
		func(r *actor.Result) { r.To = "other" },
		func(r *actor.Result) { r.Ticket = "other" },
		func(r *actor.Result) { r.ReplyLine++ },
		func(r *actor.Result) { r.Request.Kind = "teach" },
		func(r *actor.Result) { r.Response.Kind = "refer" },
		func(r *actor.Result) { r.Request.Tokens = []uint16{4, 2} },
		func(r *actor.Result) { r.Response.Tokens = []uint16{4, 1} },
		func(r *actor.Result) { r.Response.ReplyTo = a.Request.ID },
	} {
		bad := b
		change(&bad)
		if err := compare(program("rust", bad), "-text"); err == nil || out.Len() != 0 {
			t.Fatal("accepted mismatch", bad)
		}
	}
	extra := fixture("5678")
	extra.Ticket = "more"
	for _, peer := range []string{program("extra", b, extra), program("empty"), stub("failed", "echo 'actor failed' >&2; exit 1")} {
		if err := compare(peer, "-json"); err == nil || out.Len() != 0 {
			t.Fatal("accepted invalid peer")
		}
	}
	if _, err := os.Stat(wav); !os.IsNotExist(err) {
		t.Fatal("published a rejected score")
	}
	if err := compare(program("rust", b), "-json"); err != nil || out.String() != lines(a) {
		t.Fatal("expected primary trace", out.String(), err)
	}
	if data, err := os.ReadFile(wav); err != nil || len(data) <= 44 || string(data[:4]) != "RIFF" {
		t.Fatal(err)
	}
	if err := Actors("", "", []string{"-help"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	sleepy := stub("slow", "exec sleep 3")
	if err := Actors(sleepy, sleepy, []string{"-timeout", "10ms"}, io.Discard, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("timeout", err)
	}
}

func TestCompareActorProgramsV1AnyMembership(t *testing.T) {
	dir := t.TempDir()
	stub := func(name string, rows ...actor.Result) string {
		t.Helper()
		var b bytes.Buffer
		for _, r := range rows {
			if err := json.NewEncoder(&b).Encode(r); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\nprintf '%s' '"+b.String()+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mk := func(seed, to, ticket, group, await string, resp []uint16) actor.Result {
		id := func(n int) string { return strings.Repeat(seed[n:n+1], 64) }
		return actor.Result{
			From: "conductor", To: to, Ticket: ticket, Group: group, Await: await, ReplyLine: 6,
			Request:  link.Receipt{ID: id(0), Root: id(1), From: "a", Seq: 1, Kind: "say", Tokens: []uint16{1, 2}},
			Response: link.Receipt{ID: id(2), Root: id(3), From: "b", Seq: 2, Kind: "echo", Tokens: resp, ReplyTo: id(0)},
		}
	}
	// Empty v1 trace allowed (e.g. `await ... any` timed out with 0 replies).
	emptyGo, emptyRust := stub("empty-go"), stub("empty-rust")
	if err := ActorsV1(emptyGo, emptyRust, []string{"-json"}, io.Discard, io.Discard); err != nil {
		t.Fatalf("empty v1 trace rejected: %v", err)
	}
	// `any` winners from different members of the same pool match by membership.
	goAny := stub("go-any", mk("1234", "choir[1]", "round[1]", "round", "any", []uint16{1}))
	rustAny := stub("rust-any", mk("abcd", "choir[5]", "round[5]", "round", "any", []uint16{5}))
	const source = "fari 2\n# any\n"
	wav := filepath.Join(dir, "any.wav")
	if err := ActorsWithSource(goAny, rustAny, source, true, []string{"-json", "-wav", wav}, io.Discard, io.Discard); err != nil {
		t.Fatalf("any membership match rejected: %v", err)
	}
	data, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	recovered, events, err := score.ReadPerformance(bytes.NewReader(data))
	if err != nil || string(recovered) != source || len(events) != 1 || len(events[0].Fields) != 10 ||
		events[0].Fields[1] != "choir[1]" || events[0].Fields[9] != "<01>" {
		t.Fatalf("expected audio of the primary any winner: %v, %v", events, err)
	}
	// Different request or different pool or outcome presence (0 vs 1) rejected.
	badPool := stub("rust-badpool", mk("abcd", "other[5]", "round[5]", "round", "any", []uint16{5}))
	if err := ActorsV1(goAny, badPool, []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted any winner from different pool")
	}
	if err := ActorsV1(goAny, emptyRust, []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted mismatched any outcome presence")
	}
	badIdxRow := mk("abcd", "choir[5]", "round[6]", "round", "any", []uint16{5})
	if err := ActorsV1(goAny, stub("rust-badidx", badIdxRow), []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted any winner with mismatched ticket/member index")
	}
	badReqRow := mk("abcd", "choir[5]", "round[5]", "round", "any", []uint16{5})
	badReqRow.Request.Tokens = []uint16{9}
	if err := ActorsV1(goAny, stub("rust-badreq2", badReqRow), []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted any winner with mismatched request")
	}
	// `all` / `count` still require exact identity and response.
	goAll := stub("go-all", mk("1234", "choir[0]", "round[0]", "round", "all", []uint16{1}))
	rustAllDiff := stub("rust-all-diff", mk("abcd", "choir[0]", "round[0]", "round", "all", []uint16{2}))
	if err := ActorsV1(goAll, rustAllDiff, []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted mismatched all response")
	}
}
