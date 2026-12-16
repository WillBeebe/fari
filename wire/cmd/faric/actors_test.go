package main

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

	"github.com/WillBeebe/comlink/experiments/fari/wire/actor"
	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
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
		return compareActors(goPath, peer, []string{"-timeout", "2s", "-memory", "test store", format, "-wav", wav}, &out, io.Discard)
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
	if err := compareActors("", "", []string{"-help"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	sleepy := stub("slow", "exec sleep 3")
	if err := compareActors(sleepy, sleepy, []string{"-timeout", "10ms"}, io.Discard, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("timeout", err)
	}
}
